package fping

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func processProbe(t *testing.T, script string) Probe {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fping")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return Probe{Name: "test", Command: path, Hosts: []string{"host"}, Count: 2, Period: 20, Interval: time.Second}
}

func TestProcessTimeoutAndCancellation(t *testing.T) {
	p := processProbe(t, "exec sleep 10")
	p.ProcessTimeout = 100 * time.Millisecond
	start := time.Now()
	if msg, err := p.Once(context.Background()); !errors.Is(err, context.DeadlineExceeded) || len(msg.Data) != 0 {
		t.Fatalf("timeout: %#v %v", msg, err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("timeout did not stop direct child")
	}
	p.ProcessTimeout = 0
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := p.Once(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancellation: %v", err)
	}
	p.ProcessTimeout = -time.Second
	if _, err := p.Once(context.Background()); err == nil {
		t.Fatal("negative timeout accepted")
	}
	p = processProbe(t, "sleep 0.15; printf 'host : 1 -\\n' >&2; exit 1")
	if msg, err := p.Once(context.Background()); err != nil || msg.Data[0]["loss"] != 0.5 {
		t.Fatalf("default timeout or partial loss: %#v %v", msg, err)
	}
}

func TestProcessOutputLimit(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		smoke        bool
	}{
		{"combined stdout", "exec yes x", false},
		{"smoke stdout", "exec yes x", true},
		{"smoke stderr", "exec yes x >&2", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := processProbe(t, tc.script)
			p.SmokeMode = tc.smoke
			start := time.Now()
			if msg, err := p.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "output exceeds") || len(msg.Data) != 0 {
				t.Fatalf("excess output: %#v %v", msg, err)
			}
			if time.Since(start) > 3*time.Second {
				t.Fatal("excess output did not stop direct child")
			}
		})
	}
}

func TestProcessIncompletePipeDrain(t *testing.T) {
	for _, code := range []string{"0", "1", "2"} {
		t.Run(code, func(t *testing.T) {
			// The descendant exits naturally shortly after the drain timeout.
			p := processProbe(t, "sleep 2 & printf 'host : 1 -\\n' >&2; exit "+code)
			p.SmokeMode = true
			start := time.Now()
			if msg, err := p.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "pipes did not close") || len(msg.Data) != 0 {
				t.Fatalf("incomplete drain: %#v %v", msg, err)
			}
			if time.Since(start) > 3*time.Second {
				t.Fatal("pipe drain was not bounded")
			}
			time.Sleep(time.Second)
		})
	}
}

func TestProcessCancellationWhileDraining(t *testing.T) {
	p := processProbe(t, "sleep 2 & printf 'host : 1 -\\n' >&2; exit 0")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if msg, err := p.Once(ctx); !errors.Is(err, context.DeadlineExceeded) || len(msg.Data) != 0 {
		t.Fatalf("cancel during drain: %#v %v", msg, err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("cancellation did not interrupt pipe drain")
	}
	time.Sleep(2 * time.Second)
}

func TestProcessFailuresAndNoResults(t *testing.T) {
	for _, script := range []string{
		"printf 'permission denied\\n' >&2; exit 4",
		"exit 0",
		"exit 1",
		"printf 'host : 1 -\\n' >&2; exit 2",
	} {
		p := processProbe(t, script)
		if msg, err := p.Once(context.Background()); err == nil || len(msg.Data) != 0 {
			t.Fatalf("%q: %#v %v", script, msg, err)
		}
	}
}
