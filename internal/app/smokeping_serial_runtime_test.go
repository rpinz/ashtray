package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSerialSmokeRuntimeWithRRD(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to a real rrdtool executable")
	}
	dir := t.TempDir()
	binary, events, lock := filepath.Join(dir, "fping"), filepath.Join(dir, "events"), filepath.Join(dir, "measuring")
	script := fmt.Sprintf(`#!/bin/sh
for host do :; done
if ! mkdir '%s'; then printf 'overlap\n' >> '%s'; exit 1; fi
printf 'start:%%s\n' "$host" >> '%s'
sleep .05
printf '%%s : 1 2 3\n' "$host" >&2
printf 'end:%%s\n' "$host" >> '%s'
rmdir '%s'
`, lock, events, events, events, lock)
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config")
	input := fmt.Sprintf(`*** General ***
datadir = %s
concurrentprobes = no
offset = 0%%
*** Database ***
step = 1
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ first
host = 127.0.0.1
+ second
host = 127.0.0.2
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	for name, output := range cfg.SmokeRRD {
		output.Command = rrdtool
		cfg.SmokeRRD[name] = output
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done, ready := make(chan error, 1), make(chan struct{})
	go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
	stopped := false
	stop := func() {
		t.Helper()
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("runtime: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("runtime did not stop")
		}
	}
	defer stop()
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatalf("startup: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("startup timed out")
	}
	deadline := time.Now().Add(5 * time.Second)
	want := "start:127.0.0.1\nend:127.0.0.1\nstart:127.0.0.2\nend:127.0.0.2\n"
	for {
		data, err := os.ReadFile(events)
		if err == nil && strings.Count(string(data), "\n") >= 8 {
			if !strings.HasPrefix(string(data), want+want) || strings.Contains(string(data), "overlap") {
				t.Fatalf("native measurements overlap or are out of order: %q", data)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("shared cycles did not repeat: %q (%v)", data, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	for _, target := range []string{"first", "second"} {
		output, err := exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "data", target+".rrd")).CombinedOutput()
		if err != nil || !strings.Contains(string(output), "U 0 0.002 0.001 0.002 0.003") {
			t.Fatalf("serial RRD %s did not receive its own result: %s (%v)", target, output, err)
		}
	}
}
