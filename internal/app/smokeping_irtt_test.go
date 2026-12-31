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

func TestSmokePingIRTTRuntime(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	binary, path := filepath.Join(dir, "irtt"), filepath.Join(dir, "config")
	script := `#!/bin/sh
if [ "$1" = version ]; then echo 'irtt version: 0.9.0'; exit 0; fi
printf '%s\n' '{"round_trips":[{"lost":"false","delay":{"rtt":12000000}},{"lost":"false","delay":{"rtt":4000000}},{"lost":"false","delay":{"rtt":8000000}},{"lost":"true"}]}'
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ IRTT
binary = %s
pings = 5
offset = 25%%
*** Targets ***
probe = IRTT
interval = 0.25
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
	if len(cfg.SmokeIRTTProbes) != 1 || cfg.SmokeIRTTProbes[0].Count != 4 ||
		cfg.SmokeIRTTProbes[0].Options.SampleInterval != 250*time.Millisecond {
		t.Fatalf("unexpected probe configuration: %#v", cfg.SmokeIRTTProbes)
	}
	source := cfg.SmokeIRTTProbes[0].Name
	if schedule := cfg.SmokeSchedules[source]; schedule.Step != 10*time.Second || schedule.Offset != 2500*time.Millisecond {
		t.Fatalf("unexpected schedule: %#v", schedule)
	}
	delete(cfg.SmokeSchedules, source)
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
			t.Fatal("IRTT RRD update timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	output, err := exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "data", "site.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(output), "U 1 0.008 0.004 0.008 0.012 U") {
		t.Fatalf("IRTT RRD update: %s (%v)", output, err)
	}
	checkSmokeHistoryEndpoints(t, listener, cfg.SmokeIRTTProbes[0].Name, "localhost")
}
