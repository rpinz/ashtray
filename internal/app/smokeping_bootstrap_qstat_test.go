package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingQstatBootstrap(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "qstat")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '<ping>12</ping>\\n'\n"), 0700); err != nil {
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
+ Qstat
binary = %s
game = nexuizs
port = 27970
timeout = 3
sourceaddress = 192.0.2.1
sourceport = 9923-9943
*** Targets ***
probe = Qstat
slaves = agent1
+ first
host = localhost
+ second
host = localhost:1234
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
	if err != nil || len(selected.SmokeQstatProbes) != 2 {
		t.Fatalf("Qstat assignment selection: %+v (%v)", selected.SmokeQstatProbes, err)
	}
	cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeQstatProbes) != 2 || cfg.SmokeQstatProbes[0].Command != binary ||
		cfg.SmokeQstatProbes[0].Options != *assignments[0].Config.Qstat ||
		cfg.SmokeQstatProbes[1].Host != "localhost:1234" || cfg.SmokeQstatProbes[1].Count != 4 {
		t.Fatalf("unexpected Qstat bootstrap: %+v", cfg.SmokeQstatProbes)
	}
	msg, err := cfg.SmokeQstatProbes[0].Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != float64(12) {
		t.Fatalf("Qstat result: %+v (%v)", msg, err)
	}
	for _, change := range []func(*smokeping.QstatOptions){
		func(c *smokeping.QstatOptions) { c.Game = "q3s\nbinary = /bin/sh" },
		func(c *smokeping.QstatOptions) { c.Game = "-bad" },
		func(c *smokeping.QstatOptions) { c.Port = "65536" },
		func(c *smokeping.QstatOptions) { c.Timeout = "" },
		func(c *smokeping.QstatOptions) { c.Timeout = "301" },
		func(c *smokeping.QstatOptions) { c.SourceAddress = "::1" },
		func(c *smokeping.QstatOptions) { c.SourcePort = "100-2" },
	} {
		assignment := assignments[0]
		settings := *assignment.Config
		options := *settings.Qstat
		settings.Qstat = &options
		assignment.Config = &settings
		change(&options)
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
			t.Errorf("accepted invalid Qstat settings %+v", options)
		}
	}
	mismatch := assignments[1]
	settings := *mismatch.Config
	options := *settings.Qstat
	options.Game = "q3s"
	settings.Qstat, mismatch.Config = &options, &settings
	if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignments[0], mismatch}); err == nil {
		t.Error("accepted inconsistent Qstat options")
	}
}
