package fping

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSmokeSelectsFpingResultStream(t *testing.T) {
	command := filepath.Join(t.TempDir(), "fping")
	script := `#!/bin/sh
case "$7" in
  stdout) printf 'notice\nstdout : 2\n'; printf 'diagnostic on stderr\n' >&2 ;;
  stderr) printf 'diagnostic on stdout\n'; printf 'stderr : 3\n' >&2 ;;
  wrong) printf 'wrong : -\n'; exit 1 ;;
  unexpected) printf 'other : 1\n' >&2 ;;
esac
`
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := Probe{Name: "latency", Command: command, Count: 1, Period: 20, Interval: time.Second, SmokeMode: true}
	p.Hosts, p.SmokeOptions.UseStdout = []string{"stdout"}, true
	if msg, err := p.Once(context.Background()); err != nil || len(msg.Data) != 1 || msg.Data[0]["avg"] != 2.0 {
		t.Fatalf("stdout result: %#v: %v", msg, err)
	}
	p.Hosts, p.SmokeOptions.UseStdout = []string{"stderr"}, false
	if msg, err := p.Once(context.Background()); err != nil || len(msg.Data) != 1 || msg.Data[0]["avg"] != 3.0 {
		t.Fatalf("stderr result: %#v: %v", msg, err)
	}
	p.Hosts = []string{"wrong"}
	if _, err := p.Once(context.Background()); err == nil {
		t.Fatal("accepted result from unselected stream")
	}
	p.Hosts = []string{"unexpected"}
	if _, err := p.Once(context.Background()); err == nil {
		t.Fatal("accepted an unexpected target")
	}
}
