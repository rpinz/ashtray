package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingSSHBootstrap(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "ssh-keyscan")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '# localhost SSH-2.0-test\\n' >&2\n"), 0700); err != nil {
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
+ SSH
binary = %s
*** Targets ***
probe = SSH
slaves = agent1
keytype = ed25519
ssh_af = 4
port = 2222
+ first
host = localhost
+ second
host = localhost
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
	cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeSSHProbes) != 2 || cfg.SmokeSSHProbes[0].Command != binary ||
		cfg.SmokeSSHProbes[0].Options.KeyType != "ed25519" || cfg.SmokeSSHProbes[0].Options.AddressFamily != "4" ||
		cfg.SmokeSSHProbes[0].Options.Port != 2222 || cfg.SmokeSSHProbes[1].Count != 4 {
		t.Fatalf("unexpected SSH bootstrap: %+v", cfg.SmokeSSHProbes)
	}
	msg, err := cfg.SmokeSSHProbes[0].Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
		t.Fatalf("SSH result: %+v (%v)", msg, err)
	}
	for _, change := range []func(*smokeping.SSHOptions){
		func(c *smokeping.SSHOptions) { c.KeyType = "rsa\nbinary = /bin/sh" },
		func(c *smokeping.SSHOptions) { c.KeyType = "invalid" },
		func(c *smokeping.SSHOptions) { c.AddressFamily = "7" },
		func(c *smokeping.SSHOptions) { c.Port = 0 },
	} {
		assignment := assignments[0]
		settings := *assignment.Config
		options := *settings.SSH
		settings.SSH = &options
		assignment.Config = &settings
		change(&options)
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
			t.Errorf("accepted invalid SSH settings %+v", options)
		}
	}
}

func TestPerlSSHInitHostRequiresLocalApproval(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ SSH
binary = /bin/true
init_host = local.example
*** Targets ***
probe = SSH
+ local
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	wire := `$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'SSH'=>{'binary'=>'/remote/keyscan','forks'=>2,'timeout'=>1,'init_host'=>'local.example'}},
 'Targets'=>{'probe'=>'SSH','site'=>{'host'=>'127.0.0.1'}}
};`
	remote, err := smokeping.DecodePerlSenderConfig(wire)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", remote)
	if err != nil || len(cfg.SmokeSSHProbes) != 1 || cfg.SmokeSSHProbes[0].InitHost != "local.example" ||
		cfg.SmokeSSHProbes[0].Command != "/bin/true" {
		t.Fatalf("local SSH initialization contract: %+v %v", cfg.SmokeSSHProbes, err)
	}
	remote.SSHInitHost = "other.example"
	if _, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", remote); err == nil {
		t.Fatal("accepted remote initialization host that differs from local configuration")
	}
}
