package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingTCPPingBootstrap(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "tcpping")
	script := `#!/bin/sh
if [ "$3" = 1 ]; then
  printf '64 bytes, 2 ms received\nsummary\navg: 1\n'
else
  printf '%s : 2 4 6\n' "$4"
fi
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
+ TCPPing
binary = %s
*** Targets ***
probe = TCPPing
slaves = agent1
port = 443
+ first
host = localhost
+ second
host = localhost
port = 80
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
	if err != nil || len(selected.SmokeTCPProbes) != 2 {
		t.Fatalf("TCPPing assignment selection: %+v (%v)", selected.SmokeTCPProbes, err)
	}
	cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeTCPProbes) != 2 || cfg.SmokeTCPProbes[0].Command != binary ||
		cfg.SmokeTCPProbes[0].Port != 443 || cfg.SmokeTCPProbes[1].Port != 80 || cfg.SmokeTCPProbes[1].Count != 4 {
		t.Fatalf("unexpected TCPPing bootstrap: %+v", cfg.SmokeTCPProbes)
	}
	msg, err := cfg.SmokeTCPProbes[0].Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != float64(8) {
		t.Fatalf("TCPPing result: %+v (%v)", msg, err)
	}
	defaultPort := assignments[0]
	defaultSettings := *defaultPort.Config
	defaultSettings.TCPPort = 0
	defaultPort.Config = &defaultSettings
	cfg, err = LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{defaultPort})
	if err != nil || len(cfg.SmokeTCPProbes) != 1 || cfg.SmokeTCPProbes[0].Port != 0 {
		t.Fatalf("default TCPPing port: %+v (%v)", cfg.SmokeTCPProbes, err)
	}
	for _, change := range []func(*smokeping.SenderProbeConfig){
		func(c *smokeping.SenderProbeConfig) { c.TCPPort = -1 },
		func(c *smokeping.SenderProbeConfig) { c.TCPPort = 65536 },
		func(c *smokeping.SenderProbeConfig) { c.DNSLookup = "example.test" },
		func(c *smokeping.SenderProbeConfig) { c.PacketSize = 100 },
		func(c *smokeping.SenderProbeConfig) { c.Host = "localhost\nbinary = /bin/sh" },
	} {
		assignment := assignments[0]
		settings := *assignment.Config
		assignment.Config = &settings
		change(&settings)
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
			t.Errorf("accepted invalid TCPPing settings %+v", settings)
		}
	}
}
