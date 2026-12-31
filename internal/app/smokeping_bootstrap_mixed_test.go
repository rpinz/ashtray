package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingSenderBootstrapMixedProbes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /bin/true
+ NFSping
binary = /bin/true
+ DNS
binary = /bin/true
+ AnotherDNS
+ AnotherSSH
+ SSH
binary = /bin/true
+ TCPPing
binary = /bin/true
+ TraceroutePing
binary = /bin/true
+ IRTT
binary = /bin/true
+ Qstat
binary = /bin/true
+ SipSak
binary = /bin/true
+ EchoPing
binary = /bin/true
+ WebProxyFilter
deny_re = denied
min_interval = 0
+ SendEmail
from = source@example.test
to = target@example.test
*** Targets ***
+ ping
probe = FPing
host = localhost
+ nfs
probe = NFSping
host = localhost
+ dns
probe = DNS
host = localhost
lookup = example.test
pings = 3
+ anotherdns
probe = AnotherDNS
host = 127.0.0.1
lookup = example.test
pings = 4
+ anotherssh
probe = AnotherSSH
host = 127.0.0.1
pings = 5
+ ssh
probe = SSH
host = localhost
pings = 6
+ tcp
probe = TCPPing
host = localhost
port = 443
pings = 7
+ trace
probe = TraceroutePing
host = 192.0.2.1
desthost = 203.0.113.1
pings = 8
+ irtt
probe = IRTT
host = localhost:2112
pings = 9
+ qstat
probe = Qstat
host = localhost
pings = 10
+ sip
probe = SipSak
host = localhost
pings = 11
+ echo
probe = EchoPing
host = localhost
pings = 12
+ webproxy
probe = WebProxyFilter
host = localhost
pings = 13
+ mail
probe = SendEmail
host = localhost
pings = 14
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	receiver, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	var assignments []smokeping.SenderAssignment
	for _, target := range []struct {
		path  string
		pings int
	}{{"ping", 1}, {"nfs", 1}, {"dns", 3}, {"anotherdns", 4}, {"anotherssh", 5}, {"ssh", 6}, {"tcp", 7}, {"trace", 8}, {"irtt", 9}, {"qstat", 10}, {"sip", 11}, {"echo", 12}, {"webproxy", 13}, {"mail", 14}} {
		assignments = append(assignments, smokeping.SenderAssignment{
			Path: target.path, Pings: target.pings, Config: receiver.SmokeSenderConfigs[smokeSourceID(target.path)],
		})
	}
	cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Probes) != 1 || cfg.Probes[0].Count != 1 ||
		len(cfg.SmokeNFSProbes) != 1 || cfg.SmokeNFSProbes[0].Count != 1 ||
		len(cfg.SmokeDNSProbes) != 1 || cfg.SmokeDNSProbes[0].Count != 3 ||
		len(cfg.SmokeAnotherDNSProbes) != 1 || cfg.SmokeAnotherDNSProbes[0].Count != 4 ||
		len(cfg.SmokeAnotherSSHProbes) != 1 || cfg.SmokeAnotherSSHProbes[0].Count != 5 ||
		len(cfg.SmokeSSHProbes) != 1 || cfg.SmokeSSHProbes[0].Count != 6 ||
		len(cfg.SmokeTCPProbes) != 1 || cfg.SmokeTCPProbes[0].Count != 7 || cfg.SmokeTCPProbes[0].Port != 443 ||
		len(cfg.SmokeTraceroutePingProbes) != 1 || cfg.SmokeTraceroutePingProbes[0].Count != 8 ||
		len(cfg.SmokeIRTTProbes) != 1 || cfg.SmokeIRTTProbes[0].Count != 9 ||
		len(cfg.SmokeQstatProbes) != 1 || cfg.SmokeQstatProbes[0].Count != 10 ||
		len(cfg.SmokeSipSakProbes) != 1 || cfg.SmokeSipSakProbes[0].Count != 11 ||
		len(cfg.SmokeEchoPingProbes) != 1 || cfg.SmokeEchoPingProbes[0].Count != 12 ||
		len(cfg.SmokeWebProxyFilterProbes) != 1 || cfg.SmokeWebProxyFilterProbes[0].Count != 13 ||
		len(cfg.SmokeSendEmailProbes) != 1 || cfg.SmokeSendEmailProbes[0].Count != 14 {
		t.Fatalf("mixed bootstrap has incorrect probes or ping counts: %+v", cfg)
	}
}
