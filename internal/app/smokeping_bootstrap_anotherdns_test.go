package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
	"golang.org/x/net/dns/dnsmessage"
)

func TestSmokePingAnotherDNSBootstrap(t *testing.T) {
	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, err := server.ReadFrom(buf)
			if err != nil {
				return
			}
			if n >= 12 {
				response := append([]byte(nil), buf[:n]...)
				response[2], response[3] = 0x81, 0x80
				_, _ = server.WriteTo(response, addr)
			}
		}
	}()
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ AnotherDNS
*** Targets ***
probe = AnotherDNS
slaves = agent1
lookup = example.test
port = %d
mininterval = 0
timeout = 2
recordtype = AAAA
require_noerror = 1
+ first
host = 127.0.0.1
+ second
host = 127.0.0.1
pings = 4
`, filepath.Join(dir, "data"), server.LocalAddr().(*net.UDPAddr).Port)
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
	if len(cfg.SmokeAnotherDNSProbes) != 2 || cfg.SmokeAnotherDNSProbes[0].Options.RecordType != dnsmessage.TypeAAAA ||
		cfg.SmokeAnotherDNSProbes[0].Options.Timeout != 2*time.Second || !cfg.SmokeAnotherDNSProbes[0].Options.RequireNoError ||
		cfg.SmokeAnotherDNSProbes[1].Count != 4 {
		t.Fatalf("unexpected AnotherDNS bootstrap: %+v", cfg.SmokeAnotherDNSProbes)
	}
	for _, probe := range cfg.SmokeAnotherDNSProbes {
		msg, err := probe.Once(context.Background())
		if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
			t.Fatalf("AnotherDNS result: %+v (%v)", msg, err)
		}
	}
	for _, change := range []func(*smokeping.AnotherDNSOptions){
		func(c *smokeping.AnotherDNSOptions) { c.Lookup = "test\nbinary = /bin/sh" },
		func(c *smokeping.AnotherDNSOptions) { c.RecordType = dnsmessage.Type(65000) },
		func(c *smokeping.AnotherDNSOptions) { c.Timeout = 500 * time.Millisecond },
		func(c *smokeping.AnotherDNSOptions) { c.Port = 0 },
		func(c *smokeping.AnotherDNSOptions) { c.RequireNXDomain = true },
	} {
		assignment := assignments[0]
		settings := *assignment.Config
		options := *settings.AnotherDNS
		settings.AnotherDNS = &options
		assignment.Config = &settings
		change(&options)
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
			t.Errorf("accepted invalid AnotherDNS settings %+v", options)
		}
	}
}
