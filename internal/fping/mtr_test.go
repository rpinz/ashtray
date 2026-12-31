package fping

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func TestParseTracerouteFixture(t *testing.T) {
	input := "header\n1 10.0.0.1\n2 10.0.0.2\n3 10.0.0.3\n"
	expected := []byte(`["10.0.0.1","10.0.0.2","10.0.0.3"]`)
	var want []string
	if err := json.Unmarshal(expected, &want); err != nil {
		t.Fatal(err)
	}
	got, err := ParseTraceroute(string(input))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, %v; want %v", got, err, want)
	}
	got, err = ParseTraceroute("header\n1 1.1.1.1\n2 **\n3 1.1.1.1\n")
	if err != nil || !reflect.DeepEqual(got, []string{"1.1.1.1"}) {
		t.Fatalf("deduplication: %v, %v", got, err)
	}
	if _, err := ParseTraceroute("header\n1 *\n"); err == nil {
		t.Fatal("expected error for empty path")
	}
}

func TestMTROnce(t *testing.T) {
	dir := t.TempDir()
	trace := filepath.Join(dir, "traceroute")
	ping := filepath.Join(dir, "fping")
	traceScript := "#!/bin/sh\n[ \"$*\" = '-n -w1 -q1 target' ] || exit 2\nprintf 'header\\n1 10.0.0.2\\n2 *\\n3 10.0.0.1\\n4 10.0.0.2\\n'\n"
	pingScript := "#!/bin/sh\n[ \"$*\" = '-u -C2 -p20 -e 10.0.0.2 10.0.0.1' ] || exit 2\nprintf '10.0.0.2 : 1 3\\n10.0.0.1 : - -\\n' >&2\nexit 1\n"
	for name, script := range map[string]string{trace: traceScript, ping: pingScript} {
		if err := os.WriteFile(name, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	p := MTRProbe{Probe: Probe{Name: "route", Command: ping, Count: 2, Period: 20, Interval: time.Second}, Target: "target", Traceroute: trace}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	hops := msg.Data[0]["data"].(map[string]any)
	if msg.Type != "fping_mtr" || msg.Source != "route" || msg.Data[0]["host"] != "target" ||
		!reflect.DeepEqual(msg.Data[0]["hops"], []string{"10.0.0.2", "10.0.0.1"}) ||
		hops["10.0.0.2"].(map[string]any)["avg"] != 2.0 || hops["10.0.0.1"].(map[string]any)["loss"] != 1.0 {
		t.Fatalf("unexpected MTR message: %#v", msg)
	}
	p.Traceroute = filepath.Join(dir, "missing")
	if _, err := p.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "traceroute failed") {
		t.Fatalf("expected traceroute failure, got %v", err)
	}
}

func TestMTRTracerouteProcessFailures(t *testing.T) {
	for _, tc := range []struct {
		name, script, want string
		timeout            time.Duration
	}{
		{"timeout", "exec sleep 10", "traceroute process timeout", 100 * time.Millisecond},
		{"excess output", "exec yes x", "traceroute output exceeds", 0},
		{"incomplete drain", "sleep 1.3 & printf 'header\\n1 10.0.0.1\\n'; exit 0", "traceroute output pipes did not close", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			trace := filepath.Join(dir, "traceroute")
			if err := os.WriteFile(trace, []byte("#!/bin/sh\n"+tc.script+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			p := MTRProbe{Probe: Probe{Name: "route", Interval: time.Second}, Target: "target", Traceroute: trace, TracerouteTimeout: tc.timeout}
			start := time.Now()
			msg, err := p.Once(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.want) || len(msg.Data) != 0 {
				t.Fatalf("got %#v, %v", msg, err)
			}
			if time.Since(start) > 3*time.Second {
				t.Fatal("traceroute did not stop promptly")
			}
			if tc.name == "timeout" && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected deadline exceeded: %v", err)
			}
			if tc.name == "incomplete drain" {
				time.Sleep(400 * time.Millisecond)
			}
		})
	}
}

func TestMTRTracerouteTimeoutRetries(t *testing.T) {
	dir := t.TempDir()
	trace, ping := filepath.Join(dir, "traceroute"), filepath.Join(dir, "fping")
	t.Setenv("MTR_TRACE_STATE", dir)
	script := "#!/bin/sh\nif [ ! -f \"$MTR_TRACE_STATE/started\" ]; then\n  : > \"$MTR_TRACE_STATE/started\"\n  printf 'header\\n1 10.0.0.1\\n'\n  exec sleep 10\nfi\n: > \"$MTR_TRACE_STATE/retried\"\nprintf 'header\\n1 10.0.0.1\\n'\n"
	if err := os.WriteFile(trace, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ping, []byte("#!/bin/sh\nprintf '10.0.0.1 : 1 2\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p := MTRProbe{Probe: Probe{Name: "route", Command: ping, Count: 2, Period: 20, Interval: 100 * time.Millisecond},
		Target: "target", Traceroute: trace, TracerouteTimeout: 50 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	emitted := 0
	err := p.Run(ctx, func(msg message.Message) error {
		emitted++
		if _, err := os.Stat(filepath.Join(dir, "retried")); err != nil {
			t.Errorf("result emitted before retry: %v", err)
		}
		if msg.Type != "fping_mtr" || len(msg.Data) != 1 || msg.Data[0]["host"] != "target" {
			t.Errorf("unexpected result: %#v", msg)
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || emitted != 1 {
		t.Fatalf("emissions=%d error=%v", emitted, err)
	}
}

func TestMTRTracerouteCancellation(t *testing.T) {
	dir := t.TempDir()
	trace := filepath.Join(dir, "traceroute")
	if err := os.WriteFile(trace, []byte("#!/bin/sh\nexec sleep 10\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p := MTRProbe{Probe: Probe{Name: "route", Interval: time.Second}, Target: "target", Traceroute: trace, TracerouteTimeout: time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := p.Run(ctx, func(message.Message) error {
		t.Error("canceled traceroute emitted a result")
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errProcessTimeout) {
		t.Fatalf("parent cancellation: %v", err)
	}
}

func TestMTRRealTools(t *testing.T) {
	if os.Getenv("REAL_MTR_TOOLS") != "1" {
		t.Skip("set REAL_MTR_TOOLS=1 to run real traceroute and fping")
	}
	trace, err := exec.LookPath("traceroute")
	if err != nil {
		t.Fatal(err)
	}
	ping, err := exec.LookPath("fping")
	if err != nil {
		t.Fatal(err)
	}
	p := MTRProbe{Probe: Probe{Name: "route", Command: ping, Count: 2, Period: 20, Interval: time.Second, ProcessTimeout: 5 * time.Second},
		Target: "127.0.0.1", Traceroute: trace, TracerouteTimeout: 5 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	msg, err := p.Once(ctx)
	if err != nil || len(msg.Data) != 1 {
		t.Fatalf("real traceroute/fping: %#v, %v", msg, err)
	}
	hops, ok := msg.Data[0]["data"].(map[string]any)
	if !ok || hops["127.0.0.1"] == nil {
		t.Fatalf("loopback hop not measured: %#v", msg.Data)
	}
}
