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

func TestSmokePingSipSakBootstrap(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "sipsak")
	script := "#!/bin/sh\nprintf '** reply provisional received after 5 ms \\n** reply provisional received after 5 ms \\n** reply provisional received after 5 ms \\n'\n"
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
+ SipSak
binary = %s
*** Targets ***
probe = SipSak
slaves = agent1
user = alice
port = 5061
keep_second = no
sipsak_timeout = 2.5
+ first
host = localhost
+ second
host = example.test
port = 5062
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
	if err != nil || len(selected.SmokeSipSakProbes) != 2 {
		t.Fatalf("SipSak assignment selection: %+v (%v)", selected.SmokeSipSakProbes, err)
	}
	cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeSipSakProbes) != 2 || cfg.SmokeSipSakProbes[0].Command != binary ||
		cfg.SmokeSipSakProbes[0].Options != *assignments[0].Config.SipSak ||
		cfg.SmokeSipSakProbes[1].Options.Port != 5062 || cfg.SmokeSipSakProbes[1].Count != 4 {
		t.Fatalf("unexpected SipSak bootstrap: %+v", cfg.SmokeSipSakProbes)
	}
	msg, err := cfg.SmokeSipSakProbes[0].Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != float64(5) {
		t.Fatalf("SipSak result: %+v (%v)", msg, err)
	}
	for _, change := range []func(*smokeping.SipSakOptions){
		func(c *smokeping.SipSakOptions) { c.User = "alice\nbinary = /bin/sh" },
		func(c *smokeping.SipSakOptions) { c.User = "alice@other" },
		func(c *smokeping.SipSakOptions) { c.Port = -1 },
		func(c *smokeping.SipSakOptions) { c.Port = 65536 },
		func(c *smokeping.SipSakOptions) { c.Timeout = 0 },
		func(c *smokeping.SipSakOptions) { c.Timeout = 301 * time.Second },
	} {
		assignment := assignments[0]
		settings := *assignment.Config
		options := *settings.SipSak
		settings.SipSak = &options
		assignment.Config = &settings
		change(&options)
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
			t.Errorf("accepted invalid SipSak settings %+v", options)
		}
	}
	for _, timeout := range []time.Duration{time.Millisecond, 100000001, 999999999, 1001000001, 2999999999, 10000000001, 300 * time.Second} {
		assignment := assignments[0]
		settings := *assignment.Config
		options := *settings.SipSak
		options.Timeout = timeout
		settings.SipSak, assignment.Config = &options, &settings
		cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment})
		if err != nil || len(cfg.SmokeSipSakProbes) != 1 || cfg.SmokeSipSakProbes[0].Options.Timeout != timeout {
			t.Errorf("SipSak timeout %s did not round-trip: %v", timeout, err)
		}
	}
}
