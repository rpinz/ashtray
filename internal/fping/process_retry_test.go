package fping

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func TestProcessTimeoutSkipsCycleAndRetries(t *testing.T) {
	for _, mtr := range []bool{false, true} {
		t.Run(map[bool]string{false: "fping", true: "mtr"}[mtr], func(t *testing.T) {
			dir := t.TempDir()
			marker, command := filepath.Join(dir, "started"), filepath.Join(dir, "fping")
			t.Setenv("FPING_RETRY_MARKER", marker)
			script := "#!/bin/sh\nif [ ! -f \"$FPING_RETRY_MARKER\" ]; then\n  : > \"$FPING_RETRY_MARKER\"\n  printf 'host : - -\\n' >&2\n  exec sleep 10\nfi\nprintf 'host : 1 -\\n' >&2\nexit 1\n"
			if err := os.WriteFile(command, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			p := Probe{Name: "test", Command: command, Hosts: []string{"host"}, Count: 2, Period: 20,
				Interval: 150 * time.Millisecond, ProcessTimeout: 75 * time.Millisecond}
			run := p.Run
			if mtr {
				trace := filepath.Join(dir, "trace")
				if err := os.WriteFile(trace, []byte("#!/bin/sh\nprintf 'header\\n1 host\\n'\n"), 0700); err != nil {
					t.Fatal(err)
				}
				m := MTRProbe{Probe: p, Target: "target", Traceroute: trace}
				run = m.Run
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var emitted []message.Message
			err := run(ctx, func(msg message.Message) error {
				emitted = append(emitted, msg)
				cancel()
				return nil
			})
			if !errors.Is(err, context.Canceled) || len(emitted) != 1 {
				t.Fatalf("emissions=%#v err=%v", emitted, err)
			}
			if mtr {
				hops := emitted[0].Data[0]["data"].(map[string]any)
				if hops["host"].(map[string]any)["loss"] != 0.5 {
					t.Fatalf("unexpected MTR result: %#v", emitted[0])
				}
			} else if emitted[0].Data[0]["loss"] != 0.5 {
				t.Fatalf("unexpected fping result: %#v", emitted[0])
			}
		})
	}
}

func TestProcessTimeoutDoesNotSwallowCancellationOrOtherErrors(t *testing.T) {
	p := processProbe(t, "exec sleep 10")
	p.ProcessTimeout = time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := p.Run(ctx, func(message.Message) error {
		t.Error("unexpected emission")
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("parent deadline: %v", err)
	}
	p = processProbe(t, "printf 'bad arguments\\n' >&2; exit 3")
	p.ProcessTimeout = time.Second
	err = p.Run(context.Background(), func(message.Message) error {
		t.Error("unexpected emission")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "bad arguments") {
		t.Fatalf("exit error: %v", err)
	}
}
