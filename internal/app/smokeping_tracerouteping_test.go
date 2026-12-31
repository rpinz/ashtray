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

func TestLoadSmokePingTraceroutePingConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "native.conf")
	text := `*** General ***
datadir = ` + dir + `
*** Database ***
step = 20
pings = 4
AVERAGE 0.5 1 100
*** Probes ***
+ TraceroutePing
binary = /bin/traceroute
step = 20
pings = 4
offset = 50%
*** Targets ***
probe = TraceroutePing
desthost = 203.0.113.8
minttl = 5
maxttl = 12
wait = 0.5
+ region
++ router
host = 192.0.2.1
slaves = agent1
`
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(".", path)
	if err != nil {
		t.Fatal(err)
	}
	source := smokeSourceID("region/router")
	if len(cfg.SmokeTraceroutePingProbes) != 1 {
		t.Fatalf("TraceroutePing probe count: %d", len(cfg.SmokeTraceroutePingProbes))
	}
	probe := cfg.SmokeTraceroutePingProbes[0]
	if probe.Name != source || probe.Command != "/bin/traceroute" || probe.Host != "192.0.2.1" ||
		probe.DestHost != "203.0.113.8" || probe.MinTTL != 5 || probe.MaxTTL != 12 ||
		probe.Wait != 0.5 || probe.Count != 4 || probe.Interval != 20*time.Second {
		t.Fatalf("unexpected probe config: %+v", probe)
	}
	if schedule := cfg.SmokeSchedules[source]; schedule.Step != 20*time.Second || schedule.Offset != 10*time.Second {
		t.Fatalf("unexpected target schedule: %+v", schedule)
	}
	if target := cfg.SmokeTargets[source]; target.Path != "region/router" || target.Host != probe.Host || target.Pings != 4 {
		t.Fatalf("target not registered for history/distribution: %+v", target)
	}
	if !cfg.SmokeHasSlaveAssignments || len(cfg.SmokeTargetSlaves[source]) != 1 || cfg.SmokeTargetSlaves[source][0] != "agent1" {
		t.Fatalf("sender assignment not carried to distributed target state: %+v", cfg.SmokeTargetSlaves)
	}
	if outputs := cfg.ProbeOutputs[source]; len(outputs) != 2 || outputs[0] != "vodka" || outputs[1] != "rrd_"+source {
		t.Fatalf("unexpected probe outputs: %#v", outputs)
	}
	if len(cfg.Targets) != 1 || cfg.Targets[0].Source != source || len(cfg.GroupPlots) != 1 ||
		cfg.GroupPlots[0].Source != source || cfg.SmokeRRD["rrd_"+source].Step != 20 {
		t.Fatalf("target/dashboard/RRD integration missing: targets=%+v plots=%+v rrd=%+v", cfg.Targets, cfg.GroupPlots, cfg.SmokeRRD)
	}
	senderCfg, err := LoadSmokePingSenderConfig(".", path, nil, "agent1")
	if err != nil || len(senderCfg.SmokeTraceroutePingProbes) != 1 || len(senderCfg.SmokeTargets) != 1 {
		t.Fatalf("distributed sender target selection: probes=%+v targets=%+v err=%v", senderCfg.SmokeTraceroutePingProbes, senderCfg.SmokeTargets, err)
	}
}

func TestSmokePingTraceroutePingRuntime(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	binary, err := exec.LookPath("traceroute")
	if err != nil {
		t.Skip("traceroute is not installed")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ TraceroutePing
binary = %s
*** Targets ***
probe = TraceroutePing
+ site
host = 127.0.0.1
desthost = 127.0.0.1
maxttl = 2
wait = 0.2
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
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
	deadline := time.Now().Add(10 * time.Second)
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
			t.Fatal("TraceroutePing RRD update timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	output, err := exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "data", "site.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(output), "U 0 ") {
		t.Fatalf("TraceroutePing RRD update: %s (%v)", output, err)
	}
	checkSmokeHistoryEndpoints(t, listener, cfg.SmokeTraceroutePingProbes[0].Name, "127.0.0.1")
}
