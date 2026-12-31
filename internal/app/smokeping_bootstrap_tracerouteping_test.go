package app

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingTraceroutePingBootstrap(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "traceroute")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '5 192.0.2.1 3.5 ms\\n'\n"), 0700); err != nil {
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
+ TraceroutePing
binary = %s
*** Targets ***
probe = TraceroutePing
slaves = agent1
desthost = 203.0.113.8
minttl = 5
maxttl = 12
wait = 0.5
+ first
host = 192.0.2.1
+ second
host = 192.0.2.2
desthost = 203.0.113.9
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
	if err != nil || len(selected.SmokeTraceroutePingProbes) != 2 {
		t.Fatalf("TraceroutePing assignment selection: %+v (%v)", selected.SmokeTraceroutePingProbes, err)
	}
	cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeTraceroutePingProbes) != 2 || cfg.SmokeTraceroutePingProbes[0].Command != binary ||
		cfg.SmokeTraceroutePingProbes[0].DestHost != "203.0.113.8" || cfg.SmokeTraceroutePingProbes[0].MinTTL != 5 ||
		cfg.SmokeTraceroutePingProbes[0].MaxTTL != 12 || cfg.SmokeTraceroutePingProbes[0].Wait != 0.5 ||
		cfg.SmokeTraceroutePingProbes[1].DestHost != "203.0.113.9" || cfg.SmokeTraceroutePingProbes[1].Count != 4 {
		t.Fatalf("unexpected TraceroutePing bootstrap: %+v", cfg.SmokeTraceroutePingProbes)
	}
	msg, err := cfg.SmokeTraceroutePingProbes[0].Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != float64(3.5) {
		t.Fatalf("TraceroutePing result: %+v (%v)", msg, err)
	}
	for _, change := range []func(*smokeping.SenderTraceroutePingConfig){
		func(c *smokeping.SenderTraceroutePingConfig) { c.DestHost = "203.0.113.8\nbinary = /bin/sh" },
		func(c *smokeping.SenderTraceroutePingConfig) { c.DestHost = "example.test" },
		func(c *smokeping.SenderTraceroutePingConfig) { c.MinTTL = 0 },
		func(c *smokeping.SenderTraceroutePingConfig) { c.MaxTTL = 256 },
		func(c *smokeping.SenderTraceroutePingConfig) { c.MinTTL = 13 },
		func(c *smokeping.SenderTraceroutePingConfig) { c.Wait = 0 },
		func(c *smokeping.SenderTraceroutePingConfig) { c.Wait = math.NaN() },
	} {
		assignment := assignments[0]
		settings := *assignment.Config
		options := *settings.TraceroutePing
		settings.TraceroutePing = &options
		assignment.Config = &settings
		change(&options)
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
			t.Errorf("accepted invalid TraceroutePing settings %+v", options)
		}
	}
}
