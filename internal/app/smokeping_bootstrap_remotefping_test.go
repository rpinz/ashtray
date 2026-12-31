package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingRemoteFPingBootstrapKeepsRemoteShellSettingsLocal(t *testing.T) {
	dir := t.TempDir()
	localShell := filepath.Join(dir, "ssh")
	if err := os.WriteFile(localShell, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := `*** General ***
datadir = /data/smokeping
*** Database ***
step = 30
pings = 5
AVERAGE 0.5 1 288
*** Probes ***
+ RemoteFPing
binary = ` + localShell + `
rbinary = /remote/fping
rhost = probe.example.net
ruser = operator
rport = 2222
blazemode = true
*** Targets ***
probe = RemoteFPing
slaves = agent1
+ remote
host = router.example.net
`
	configPath := filepath.Join(dir, "config")
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}

	receiver, err := LoadSmokePingConfig(dir, configPath)
	if err != nil {
		t.Fatal(err)
	}
	assignment := receiver.SmokeSenderConfigs[smokeSourceID("remote")]
	if assignment == nil || assignment.Probe != "RemoteFPing" || assignment.Host != "router.example.net" {
		t.Fatalf("unexpected RemoteFPing assignment: %+v", assignment)
	}
	wire, err := json.Marshal(assignment)
	if err != nil {
		t.Fatal(err)
	}
	for _, localOnly := range []string{"probe.example.net", "/remote/fping", "operator", "2222"} {
		if strings.Contains(string(wire), localOnly) {
			t.Fatalf("wire assignment contains local RemoteFPing setting %q: %s", localOnly, wire)
		}
	}

	sender, err := LoadSmokePingSenderBootstrap(dir, configPath, "agent1", []smokeping.SenderAssignment{{
		Path: "remote", Pings: 4, Config: assignment,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(sender.Probes) != 1 {
		t.Fatalf("sender probes: %+v", sender.Probes)
	}
	probe := sender.Probes[0]
	if probe.Command != localShell || probe.Count != 4 || !reflect.DeepEqual(probe.Hosts, []string{"router.example.net"}) ||
		!reflect.DeepEqual(probe.CommandArgs, []string{"-loperator", "-p2222", "probe.example.net", "/remote/fping"}) ||
		probe.SmokeOptions.BlazeMode != true {
		t.Fatalf("unexpected sender RemoteFPing probe: %+v", probe)
	}
}
