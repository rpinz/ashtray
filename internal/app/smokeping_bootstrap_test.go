package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingSenderBootstrap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "local.conf")
	text := fmt.Sprintf(`*** Presentation ***
+ detail
width = 600
height = 200
unison_tolerance = 2.5
Hourly 1h
Daily 1d
*** General ***
datadir = %s
*** Database ***
step = 60
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /bin/true
*** Targets ***
probe = FPing
nomasterpoll = yes
+ placeholder
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}

	receiver, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if receiver.SmokeUnisonTolerance != 2.5 {
		t.Fatalf("receiver lost unison tolerance: %v", receiver.SmokeUnisonTolerance)
	}
	advertised := receiver.SmokeSenderConfigs[smokeSourceID("placeholder")]
	if advertised == nil || advertised.Host != "localhost" || advertised.Probe != "FPing" || advertised.Step != 60 {
		t.Fatalf("receiver omitted remote-only probe settings: %+v", advertised)
	}
	hostInterval, timeout := 30, 500
	base := smokeping.SenderAssignment{Path: "remote/router", Pings: 3, Config: &smokeping.SenderProbeConfig{
		Host: "192.0.2.1", Probe: "FPing", Step: 30, Offset: "20%", Protocol: "4", MinIntervalMillis: 10,
		HostIntervalMillis: &hostInterval, TimeoutMillis: &timeout, ProcessTimeout: 2 * time.Second, PacketSize: 64,
	}}
	cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{base})
	if err != nil {
		t.Fatal(err)
	}
	id := smokeSourceID("remote/router")
	if len(cfg.Probes) != 1 || cfg.Probes[0].Command != "/bin/true" || cfg.Probes[0].Hosts[0] != "192.0.2.1" ||
		cfg.Probes[0].Count != 3 || cfg.Probes[0].Interval != 30*time.Second ||
		cfg.Probes[0].ProcessTimeout != 2*time.Second || cfg.Probes[0].SmokeOptions.PacketSize != 64 ||
		cfg.SmokeSchedules[id].Offset != 6*time.Second || cfg.SmokeTargets[id].Path != "remote/router" {
		t.Fatalf("unexpected bootstrap configuration: %+v %+v", cfg.Probes, cfg.SmokeSchedules)
	}
	for _, tc := range []struct {
		name   string
		change func(*smokeping.SenderAssignment)
	}{
		{"missing config", func(a *smokeping.SenderAssignment) { a.Config = nil }},
		{"unsafe path", func(a *smokeping.SenderAssignment) { a.Path = "../etc" }},
		{"unsupported probe", func(a *smokeping.SenderAssignment) { a.Config.Probe = "DNS" }},
		{"missing local binary", func(a *smokeping.SenderAssignment) { a.Config.Probe = "FPing6" }},
		{"invalid host", func(a *smokeping.SenderAssignment) { a.Config.Host = "-invalid" }},
		{"injected config", func(a *smokeping.SenderAssignment) { a.Config.Host = "localhost\nbinary = /bin/sh" }},
		{"comment injection", func(a *smokeping.SenderAssignment) { a.Config.Host = "localhost#other" }},
		{"line continuation", func(a *smokeping.SenderAssignment) { a.Config.Host = `localhost\` }},
		{"invalid protocol", func(a *smokeping.SenderAssignment) { a.Config.Protocol = "8" }},
		{"invalid interval", func(a *smokeping.SenderAssignment) { a.Config.MinIntervalMillis = -1 }},
		{"unexpected TCP port", func(a *smokeping.SenderAssignment) { a.Config.TCPPort = 443 }},
		{"unexpected NFS TCP", func(a *smokeping.SenderAssignment) { a.Config.NFSTCP = true }},
		{"unexpected traceroute", func(a *smokeping.SenderAssignment) {
			a.Config.TraceroutePing = &smokeping.SenderTraceroutePingConfig{}
		}},
		{"unexpected IRTT", func(a *smokeping.SenderAssignment) { a.Config.IRTT = &smokeping.IRTTOptions{} }},
		{"unexpected Qstat", func(a *smokeping.SenderAssignment) { a.Config.Qstat = &smokeping.QstatOptions{} }},
		{"unexpected SipSak", func(a *smokeping.SenderAssignment) { a.Config.SipSak = &smokeping.SipSakOptions{} }},
		{"unexpected EchoPing", func(a *smokeping.SenderAssignment) { a.Config.EchoPing = &smokeping.SenderEchoPingConfig{} }},
		{"unexpected WebProxyFilter", func(a *smokeping.SenderAssignment) {
			a.Config.WebProxyFilter = &smokeping.SenderWebProxyFilterConfig{}
		}},
		{"unexpected SendEmail", func(a *smokeping.SenderAssignment) {
			a.Config.SendEmail = &smokeping.SenderSendEmailConfig{}
		}},
		{"invalid pings", func(a *smokeping.SenderAssignment) { a.Pings = 1001 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assignment := base
			copied := *base.Config
			assignment.Config = &copied
			tc.change(&assignment)
			if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
	duplicate := []smokeping.SenderAssignment{base, base}
	if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", duplicate); err == nil {
		t.Fatal("duplicate target accepted")
	}
}
