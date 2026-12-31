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

func TestSmokePingSipSakRuntime(t *testing.T) {
	dir := t.TempDir()
	binary, path := filepath.Join(dir, "sipsak"), filepath.Join(dir, "config")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '** reply received after 12 ms \\n** reply received after 30 ms \\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ SipSak
binary = %s
*** Targets ***
probe = SipSak
slaves = agent1
user = alice
+ site
host = localhost
pings = 4
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := LoadSmokePingSenderConfig(dir, path, nil, "agent1")
	if err != nil || len(sender.SmokeSipSakProbes) != 1 || sender.SmokeSipSakProbes[0].Count != 4 {
		t.Fatalf("sender selection: %#v %v", sender.SmokeSipSakProbes, err)
	}
	if _, err := LoadSmokePingSenderConfig(dir, path, nil, "agent2"); err == nil {
		t.Fatal("selected unassigned sender")
	}
	if len(cfg.SmokeSipSakProbes) != 1 || cfg.SmokeSipSakProbes[0].Options.User != "alice" {
		t.Fatalf("configuration: %#v", cfg.SmokeSipSakProbes)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(text, "binary = "+binary, "binary = "+binary+"\noffset = 25%", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	scheduled, err := LoadSmokePingConfig(dir, path)
	if err != nil || scheduled.SmokeSchedules[cfg.SmokeSipSakProbes[0].Name] != (SmokeSchedule{Step: 10 * time.Second, Offset: 2500 * time.Millisecond}) {
		t.Fatalf("schedule: %#v %v", scheduled.SmokeSchedules, err)
	}
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	marker := instrumentSmokeRRD(t, &cfg, rrdtool, dir)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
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
		select {
		case err := <-done:
			done <- err
			t.Fatalf("runtime stopped: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("SipSak RRD update timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	output, err := exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "data", "site.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(output), "U 2 0.03 U 0.012 0.03 U") {
		t.Fatalf("RRD update: %s (%v)", output, err)
	}
	checkSmokeHistoryEndpoints(t, listener, cfg.SmokeSipSakProbes[0].Name, "localhost")
}
