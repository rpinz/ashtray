package smokeping

import (
	"bytes"
	"context"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTraceroutePingArgumentsAndSamples(t *testing.T) {
	probe := TraceroutePingProbe{
		Name: "route", Command: "/bin/traceroute", Host: "192.0.2.1",
		DestHost: "198.51.100.8", Count: 3, MinTTL: 4, MaxTTL: 17,
		Wait: 0.5, Interval: 30 * time.Second,
	}
	wantArgs := []string{"-n", "-w", "0.5", "-f", "4", "-m", "17", "-q", "1", "198.51.100.8"}
	if got := probe.args(); !reflect.DeepEqual(got, wantArgs) {
		t.Fatalf("arguments = %#v, want %#v", got, wantArgs)
	}
	output := `traceroute to 198.51.100.8
 1  192.0.2.1  1.25 ms
 2  192.0.2.2  500 usec
 3  192.0.2.1  0.002 seconds
 4  192.0.2.1  * ms
 5  not-an-ip  4.5 ms
 6  192.0.2.1  2.5 ms !H
 7  192.0.2.1  3.5
`
	got := ParseTraceroutePingRTTs(output, "192.0.2.1")
	want := []float64{1.25, 2}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parsed samples = %#v, want %#v", got, want)
	}
}

func TestTraceroutePingOnceProducesSmokeSamples(t *testing.T) {
	probe := TraceroutePingProbe{
		Name: "route", Command: "/bin/traceroute", Host: "192.0.2.1",
		DestHost: "198.51.100.8", Count: 2, MinTTL: 1, MaxTTL: 4,
		Wait: 0.1, Interval: time.Second,
	}
	// A numeric destination is passed as one exec argument; this test exercises
	// message construction independently from the local network trace below.
	values := ParseTraceroutePingRTTs(" 1  192.0.2.1  3.5 ms\n", probe.Host)
	if len(values) != 1 {
		t.Fatalf("parse fixture: %v", values)
	}
	msg, err := sampleMessage(probe.Name, probe.Host, probe.Count, 10, values)
	if err != nil {
		t.Fatal(err)
	}
	row := msg.Data[0]
	if msg.Type != "fping" || msg.Source != "route" || row["host"] != probe.Host ||
		row["cnt"] != 2 || row["loss"] != 0.5 || row["median"] != 3.5 || row["avg"] != 3.5 {
		t.Fatalf("unexpected SmokePing sample: %#v", msg)
	}
	if math.IsNaN(row["median"].(float64)) {
		t.Fatal("median is not finite")
	}
}

func TestTraceroutePingLoopback(t *testing.T) {
	command, err := exec.LookPath("traceroute")
	if err != nil {
		t.Skip("traceroute is not installed")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	probe := TraceroutePingProbe{
		Name: "loopback", Command: command, Host: "127.0.0.1",
		DestHost: "127.0.0.1", Count: 1, MinTTL: 1, MaxTTL: 2,
		Wait: 0.2, Interval: time.Second,
	}
	msg, err := probe.Once(ctx)
	if err != nil {
		t.Skipf("local traceroute cannot run in this environment: %v", err)
	}
	if loss := msg.Data[0]["loss"].(float64); loss != 0 {
		t.Fatalf("loopback traceroute did not report the router: %#v", msg.Data[0])
	}
}

func TestTraceroutePingCommandFailuresAreReported(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "traceroute")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$TRACE_ARGS\"\necho 'unsupported option' >&2\nexit 2\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	argsFile := filepath.Join(dir, "args")
	t.Setenv("TRACE_ARGS", argsFile)
	var logs bytes.Buffer
	writer := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(writer) })
	p := TraceroutePingProbe{Name: "route", Command: path, Host: "192.0.2.1",
		DestHost: "198.51.100.8", Count: 1, MinTTL: 1, MaxTTL: 4, Wait: 0.1, Interval: time.Second}
	msg, err := p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != 1.0 {
		t.Fatalf("failed trace should produce loss: %#v, %v", msg, err)
	}
	if !strings.Contains(logs.String(), "unsupported option") || !strings.Contains(logs.String(), "exit status 2") {
		t.Fatalf("missing traceroute failure diagnostic: %s", logs.String())
	}
	data, err := os.ReadFile(argsFile)
	if err != nil || strings.Join(p.args(), "\n")+"\n" != string(data) {
		t.Fatalf("unexpected executed arguments: %q, %v", data, err)
	}
}

func TestTraceroutePingOutputLimit(t *testing.T) {
	for _, redirect := range []string{"", " >&2"} {
		path := filepath.Join(t.TempDir(), "traceroute")
		if err := os.WriteFile(path, []byte("#!/bin/sh\nhead -c 1200000 /dev/zero"+redirect+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		p := TraceroutePingProbe{Name: "route", Command: path, Host: "192.0.2.1",
			DestHost: "198.51.100.8", Count: 1, MinTTL: 1, MaxTTL: 4, Wait: 1, Interval: time.Second}
		if _, err := p.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "output exceeds") {
			t.Fatalf("oversized output (%q) was not rejected: %v", redirect, err)
		}
	}
}
