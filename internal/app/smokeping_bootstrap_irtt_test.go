package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingIRTTBootstrap(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "irtt")
	script := `#!/bin/sh
if [ "$1" = version ]; then echo 'irtt version: 0.9.0'; exit 0; fi
printf '%s\n' '{"round_trips":[{"lost":"false","delay":{"rtt":12000000}},{"lost":"false","delay":{"rtt":4000000}},{"lost":"false","delay":{"rtt":8000000}}]}'
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ IRTT
binary = %s
*** Targets ***
probe = IRTT
slaves = agent1
interval = 0.25
metric = rtt
dscp = 0x10
length = 256
localaddr = 127.0.0.1
ipversion = 4
fill = pattern:abcd
serverfill = rand
+ first
host = localhost:2112
+ second
host = localhost
metric = ipdv
pings = 4
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	receiver, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	assignments := []smokeping.SenderAssignment{
		{Path: "first", Pings: 3, Config: receiver.SmokeSenderConfigs[smokeSourceID("first")]},
		{Path: "second", Pings: 4, Config: receiver.SmokeSenderConfigs[smokeSourceID("second")]},
	}
	selected, err := LoadSmokePingSenderAssignments(dir, path, "agent1", assignments)
	if err != nil || len(selected.SmokeIRTTProbes) != 2 {
		t.Fatalf("IRTT assignment selection: %+v (%v)", selected.SmokeIRTTProbes, err)
	}
	cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeIRTTProbes) != 2 || cfg.SmokeIRTTProbes[0].Command != binary ||
		cfg.SmokeIRTTProbes[0].Options != *assignments[0].Config.IRTT ||
		cfg.SmokeIRTTProbes[1].Options.Metric != "ipdv" || cfg.SmokeIRTTProbes[1].Count != 4 {
		t.Fatalf("unexpected IRTT bootstrap: %+v", cfg.SmokeIRTTProbes)
	}
	msg, err := cfg.SmokeIRTTProbes[0].Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != float64(8) {
		t.Fatalf("IRTT result: %+v (%v)", msg, err)
	}
	for _, change := range []func(*smokeping.IRTTOptions){
		func(c *smokeping.IRTTOptions) { c.Metric = "rtt\nbinary = /bin/sh" },
		func(c *smokeping.IRTTOptions) { c.Metric = "invalid" },
		func(c *smokeping.IRTTOptions) { c.SampleInterval = 0 },
		func(c *smokeping.IRTTOptions) { c.SampleInterval = 25 * time.Hour },
		func(c *smokeping.IRTTOptions) { c.DSCP = "256" },
		func(c *smokeping.IRTTOptions) { c.Length = -1 },
		func(c *smokeping.IRTTOptions) { c.Fill = "pattern:xxx" },
	} {
		assignment := assignments[0]
		settings := *assignment.Config
		options := *settings.IRTT
		settings.IRTT = &options
		assignment.Config = &settings
		change(&options)
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
			t.Errorf("accepted invalid IRTT settings %+v", options)
		}
	}
}
