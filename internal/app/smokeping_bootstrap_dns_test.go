package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingDNSBootstrap(t *testing.T) {
	dir := t.TempDir()
	dig := filepath.Join(dir, "dig")
	if err := os.WriteFile(dig, []byte("#!/bin/sh\nprintf ';; ->>HEADER<<- opcode: QUERY, status: NOERROR, id: 1\\n;; flags: qr; ANSWER: 1,\\nQuery time: 7 msec\\n'\n"), 0700); err != nil {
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
+ DNS
binary = %s
*** Targets ***
probe = DNS
slaves = agent1
timeout = 0.1
require_noerror = 1
require_answers = 1
lookup = example.com
+ first
host = localhost
+ second
host = localhost
pings = 4
`, filepath.Join(dir, "data"), dig)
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
	assigned, err := LoadSmokePingSenderAssignments(dir, path, "agent1", assignments)
	if err != nil || len(assigned.SmokeDNSProbes) != 2 {
		t.Fatalf("DNS assignment selection: %+v (%v)", assigned.SmokeDNSProbes, err)
	}
	cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeDNSProbes) != 2 || cfg.SmokeDNSProbes[0].Command != dig ||
		cfg.SmokeDNSProbes[0].Lookup != "example.com" || cfg.SmokeDNSProbes[0].Server != "localhost" ||
		cfg.SmokeDNSProbes[0].Timeout != 100*time.Millisecond || !cfg.SmokeDNSProbes[0].RequireNoError ||
		cfg.SmokeDNSProbes[0].RequireAnswers != 1 || cfg.SmokeDNSProbes[1].Count != 4 {
		t.Fatalf("unexpected DNS bootstrap: %+v", cfg.SmokeDNSProbes)
	}
	for _, probe := range cfg.SmokeDNSProbes {
		msg, err := probe.Once(context.Background())
		if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != float64(7) {
			t.Fatalf("DNS result: %+v (%v)", msg, err)
		}
	}
	for _, change := range []func(*smokeping.SenderProbeConfig){
		func(c *smokeping.SenderProbeConfig) { c.DNSLookup = "-bad" },
		func(c *smokeping.SenderProbeConfig) { c.DNSServer = "localhost\nbinary = /bin/sh" },
		func(c *smokeping.SenderProbeConfig) { c.DNSTimeout = 0 },
		func(c *smokeping.SenderProbeConfig) { c.DNSRequireAnswers = 65536 },
		func(c *smokeping.SenderProbeConfig) { c.PacketSize = 100 },
	} {
		assignment := assignments[0]
		settings := *assignment.Config
		assignment.Config = &settings
		change(&settings)
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
			t.Errorf("accepted invalid DNS settings %+v", settings)
		}
	}
}

func TestEncryptedDNSSenderEndpointStaysLocal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ DNS
*** Targets ***
probe = DNS
slaves = agent1
lookup = example.com
transport = doh
endpoint = https://resolver.example/dns-query
require_noerror = 1
+ first
host = example.com
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	receiver, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	id := smokeSourceID("first")
	if len(receiver.SmokeDNSProbes) != 1 || receiver.SmokeDNSProbes[0].Transport != "doh" ||
		receiver.SmokeDNSProbes[0].Endpoint != "https://resolver.example/dns-query" ||
		receiver.SmokeRRD["rrd_"+id].Pings != 3 || receiver.SmokeTargets[id].Host != "example.com" {
		t.Fatalf("encrypted DNS was not mapped into native measurement outputs: %+v", receiver.SmokeDNSProbes)
	}
	settings := receiver.SmokeSenderConfigs[smokeSourceID("first")]
	if settings == nil || settings.DNSTransport != "doh" || settings.DNSLookup != "" ||
		settings.DNSServer != "" || settings.DNSTimeout != 0 || settings.DNSRequireNoError ||
		settings.DNSRequireAnswers != 0 {
		t.Fatalf("receiver assignment exposed sender-local DNS controls: %+v", settings)
	}
	encoded, err := json.Marshal(settings)
	if err != nil || strings.Contains(string(encoded), "resolver.example") || strings.Contains(string(encoded), "dns-query") {
		t.Fatalf("receiver assignment serialized DoH endpoint controls: %s (%v)", encoded, err)
	}
	assignment := smokeping.SenderAssignment{Path: "first", Pings: 3, Config: settings}
	sender, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment})
	if err != nil {
		t.Fatal(err)
	}
	if len(sender.SmokeDNSProbes) != 1 || sender.SmokeDNSProbes[0].Transport != "doh" ||
		sender.SmokeDNSProbes[0].Endpoint != "https://resolver.example/dns-query" ||
		sender.SmokeDNSProbes[0].Lookup != "example.com" || !sender.SmokeDNSProbes[0].RequireNoError {
		t.Fatalf("sender did not apply local encrypted DNS configuration: %+v", sender.SmokeDNSProbes)
	}
	for _, mutate := range []func(*smokeping.SenderProbeConfig){
		func(s *smokeping.SenderProbeConfig) { s.DNSLookup = "attacker.example" },
		func(s *smokeping.SenderProbeConfig) { s.DNSTransport = "dot" },
		func(s *smokeping.SenderProbeConfig) { s.DNSServer = "resolver.attacker.example" },
	} {
		candidate := *settings
		mutate(&candidate)
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{
			{Path: "first", Pings: 3, Config: &candidate},
		}); err == nil {
			t.Errorf("accepted receiver-controlled encrypted DNS setting: %+v", candidate)
		}
	}
	remote := smokeping.PerlSenderConfiguration{
		Generation: 1, Assignments: []smokeping.SenderAssignment{assignment},
	}
	if _, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent1", remote); err == nil {
		t.Fatal("accepted encrypted DNS through Perl sender configuration")
	}

	dotText := strings.ReplaceAll(text, "transport = doh", "transport = dot")
	dotText = strings.ReplaceAll(dotText, "endpoint = https://resolver.example/dns-query", "server = 192.0.2.53\ntls_server_name = resolver.example")
	if err := os.WriteFile(path, []byte(dotText), 0600); err != nil {
		t.Fatal(err)
	}
	dotReceiver, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	dotSettings := dotReceiver.SmokeSenderConfigs[smokeSourceID("first")]
	if dotSettings == nil || dotSettings.DNSTransport != "dot" || dotSettings.DNSServer != "" {
		t.Fatalf("receiver assignment exposed sender-local DoT server name: %+v", dotSettings)
	}
	encoded, err = json.Marshal(dotSettings)
	if err != nil || strings.Contains(string(encoded), "192.0.2.53") || strings.Contains(string(encoded), "resolver.example") {
		t.Fatalf("receiver assignment serialized DoT endpoint controls: %s (%v)", encoded, err)
	}
	dotSender, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{
		{Path: "first", Pings: 3, Config: dotSettings},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(dotSender.SmokeDNSProbes) != 1 || dotSender.SmokeDNSProbes[0].Server != "192.0.2.53" ||
		dotSender.SmokeDNSProbes[0].TLSServerName != "resolver.example" {
		t.Fatalf("sender did not apply local DoT endpoint and TLS name: %+v", dotSender.SmokeDNSProbes)
	}
}
