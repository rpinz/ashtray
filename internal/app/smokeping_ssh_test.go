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

func TestSmokePingSSHRuntime(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "ssh-keyscan")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '# localhost SSH-2.0-test\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ SSH
binary = %s
*** Targets ***
probe = SSH
pings = 4
+ site
host = localhost
rawlog = %%G-W%%V
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeSSHProbes) != 1 || cfg.SmokeSSHProbes[0].Count != 4 {
		t.Fatalf("SSH not configured: %+v", cfg)
	}
	for _, target := range cfg.SmokeTargets {
		if target.Pings != 4 {
			t.Fatalf("wrong distributed ping count: %+v", target)
		}
	}
	for _, store := range cfg.SmokeRRD {
		if store.Pings != 4 {
			t.Fatalf("wrong RRD ping count: %+v", store)
		}
	}
	marker := instrumentSmokeRRD(t, &cfg, rrdtool, dir)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	started := time.Now()
	go func() { done <- Run(ctx, listener, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("SSH RRD update timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	output, err := exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "data", "site.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(output), "ping4") || !strings.Contains(string(output), "U 0 ") {
		t.Fatalf("SSH RRD update: %s (%v)", output, err)
	}
	logs, err := filepath.Glob(filepath.Join(dir, "data", "site.*.csv"))
	if err != nil || len(logs) != 1 {
		t.Fatalf("SSH rawlog files: %v (%v)", logs, err)
	}
	startYear, startWeek := started.ISOWeek()
	endYear, endWeek := time.Now().ISOWeek()
	basename := filepath.Base(logs[0])
	if basename != fmt.Sprintf("site.%04d-W%02d.csv", startYear, startWeek) &&
		basename != fmt.Sprintf("site.%04d-W%02d.csv", endYear, endWeek) {
		t.Fatalf("SSH rawlog did not use the sample's ISO week: %s", basename)
	}
	raw, err := os.ReadFile(logs[0])
	if err != nil || len(strings.Split(strings.TrimSpace(string(raw)), "\t")) != 8 || !strings.Contains(string(raw), "\tU\t0\t") {
		t.Fatalf("SSH rawlog record: %s (%v)", raw, err)
	}
	checkSmokeHistoryEndpoints(t, listener, cfg.SmokeSSHProbes[0].Name, "localhost")
}
