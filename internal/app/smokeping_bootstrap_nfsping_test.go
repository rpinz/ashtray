package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingNFSpingBootstrap(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "nfsping")
	script := `#!/bin/sh
if [ "$2" = 1 ]; then
  printf 'reply 2 ms received\nsummary\navg: 1\n'
else
  printf 'localhost : 99 2 4 6\n' >&2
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
+ NFSping
binary = %s
tcp = true
blazemode = true
timeout = 1.5
hostinterval = 2.5
*** Targets ***
probe = NFSping
slaves = agent1
+ first
host = localhost
+ second
host = localhost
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
		{Path: "second", Pings: 3, Config: receiver.SmokeSenderConfigs[smokeSourceID("second")]},
	}
	selected, err := LoadSmokePingSenderAssignments(dir, path, "agent1", assignments)
	if err != nil || len(selected.SmokeNFSProbes) != 2 {
		t.Fatalf("NFSping assignment selection: %+v (%v)", selected.SmokeNFSProbes, err)
	}
	cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeNFSProbes) != 2 || cfg.SmokeNFSProbes[0].Command != binary ||
		!cfg.SmokeNFSProbes[0].TCP || !cfg.SmokeNFSProbes[0].BlazeMode ||
		cfg.SmokeNFSProbes[0].TimeoutMillis == nil || *cfg.SmokeNFSProbes[0].TimeoutMillis != 1500 ||
		cfg.SmokeNFSProbes[0].HostIntervalMillis == nil || *cfg.SmokeNFSProbes[0].HostIntervalMillis != 2500 {
		t.Fatalf("unexpected NFSping bootstrap: %+v", cfg.SmokeNFSProbes)
	}
	msg, err := cfg.SmokeNFSProbes[0].Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != float64(8) {
		t.Fatalf("NFSping result: %+v (%v)", msg, err)
	}
	for _, change := range []func(*smokeping.SenderProbeConfig){
		func(c *smokeping.SenderProbeConfig) { c.MinIntervalMillis = -1 },
		func(c *smokeping.SenderProbeConfig) { c.Protocol = "6" },
		func(c *smokeping.SenderProbeConfig) { c.UseStdout = true },
		func(c *smokeping.SenderProbeConfig) { c.PacketSize = 100 },
		func(c *smokeping.SenderProbeConfig) { c.DNSLookup = "example.test" },
		func(c *smokeping.SenderProbeConfig) { c.Host = "localhost\nbinary = /bin/sh" },
	} {
		assignment := assignments[0]
		settings := *assignment.Config
		assignment.Config = &settings
		change(&settings)
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
			t.Errorf("accepted invalid NFSping settings %+v", settings)
		}
	}
	mismatch := assignments[1]
	settings := *mismatch.Config
	settings.NFSTCP = false
	mismatch.Config = &settings
	if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignments[0], mismatch}); err == nil {
		t.Error("accepted inconsistent NFSping options")
	}
}
