package smokeping

import (
	"crypto/md5"
	"encoding/base64"
	"reflect"
	"strings"
	"testing"
)

const minimalConfig = `# Basic SmokePing deployment
*** General ***
datadir = /data/smokeping
piddir = /run/smokeping
*** Database ***
step = 300
pings = 5
AVERAGE 0.5 1 288
MAX 0.5 12 100
*** Probes ***
+ FPing
binary = /usr/bin/fping
*** Targets ***
probe = FPing
+ site1
menu = Site 1
++ router
host = router.example.net
menu = Router
++ nested
+++ server
host = 192.0.2.1
+ site2
++ router
host = router.example.net
`

func TestParseFPingConfig(t *testing.T) {
	cfg, err := Parse(strings.NewReader(minimalConfig))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DataDir != "/data/smokeping" || cfg.Probes["FPing"].Binary != "/usr/bin/fping" || cfg.Step != 300 || cfg.Pings != 5 ||
		len(cfg.Archives) != 2 || cfg.Archives[0] != "RRA:AVERAGE:0.5:1:288" || len(cfg.Warnings) != 1 {
		t.Fatalf("unexpected config: %#v", cfg)
	}
	want := []Target{
		{Path: "site1/router", Host: "router.example.net", Label: "Router", Probe: "FPing"},
		{Path: "site1/nested/server", Host: "192.0.2.1", Label: "192.0.2.1", Probe: "FPing"},
		{Path: "site2/router", Host: "router.example.net", Label: "router.example.net", Probe: "FPing"},
	}
	if len(cfg.Targets) != len(want) {
		t.Fatalf("targets: %#v", cfg.Targets)
	}
	for i := range want {
		if !reflect.DeepEqual(cfg.Targets[i], want[i]) {
			t.Errorf("target %d = %#v, want %#v", i, cfg.Targets[i], want[i])
		}
	}
}

func TestParseFPingOptions(t *testing.T) {
	input := strings.Replace(minimalConfig, "binary = /usr/bin/fping", "binary = /usr/bin/fping\nmininterval = .0025\nhostinterval = 1.5\ntimeout = .0005\npacketsize = 128", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	probe := cfg.Probes["FPing"]
	if probe.MinIntervalMillis != 2 || probe.HostIntervalMillis == nil || *probe.HostIntervalMillis != 1500 ||
		probe.TimeoutMillis == nil || *probe.TimeoutMillis != 0 || probe.PacketSize != 128 {
		t.Fatalf("unexpected FPing options: %#v", cfg)
	}
}

func TestParseTraceroutePingConfigAndInheritance(t *testing.T) {
	input := `*** General ***
datadir = /var/lib/smokeping
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 288
*** Probes ***
+ TraceroutePing
binary = /bin/traceroute
step = 20
pings = 4
offset = 25%
*** Targets ***
probe = TraceroutePing
desthost = 203.0.113.8
minttl = 5
maxttl = 12
wait = 0.5
+ region
pings = 6
++ first
host = 192.0.2.1
++ second
host = 192.0.2.2
desthost = 198.51.100.8
`
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Probes["TraceroutePing"].Binary != "/bin/traceroute" || cfg.Probes["TraceroutePing"].Pings != 4 || len(cfg.Targets) != 2 {
		t.Fatalf("unexpected probe or target count: %#v", cfg)
	}
	first, second := cfg.Targets[0], cfg.Targets[1]
	if first.Host != "192.0.2.1" || first.TraceDestHost != "203.0.113.8" ||
		first.TraceMinTTL != 5 || first.TraceMaxTTL != 12 || first.TraceWait != 0.5 || first.Pings != 6 {
		t.Fatalf("unexpected inherited TraceroutePing options: %+v", first)
	}
	if second.Host != "192.0.2.2" || second.TraceDestHost != "198.51.100.8" ||
		second.TraceMinTTL != 5 || second.TraceMaxTTL != 12 {
		t.Fatalf("target override was not inherited correctly: %+v", second)
	}
	for _, invalid := range []struct {
		name, replacement string
	}{
		{"missing destination", "desthost = 203.0.113.8\n"},
		{"DNS host", "host = router.example.net"},
		{"IPv6 destination", "desthost = 2001:db8::8"},
		{"reversed TTL", "minttl = 13"},
		{"unsupported binaryv6", "binaryv6 = /bin/traceroute6"},
	} {
		bad := input
		if invalid.name == "missing destination" {
			bad = strings.Replace(bad, invalid.replacement, "", 1)
		} else if invalid.name == "DNS host" {
			bad = strings.Replace(bad, "host = 192.0.2.1", invalid.replacement, 1)
		} else if invalid.name == "IPv6 destination" {
			bad = strings.Replace(bad, "desthost = 203.0.113.8", invalid.replacement, 1)
		} else if invalid.name == "reversed TTL" {
			bad = strings.Replace(bad, "minttl = 5", invalid.replacement, 1)
		} else {
			bad = strings.Replace(bad, "binary = /bin/traceroute", "binary = /bin/traceroute\n"+invalid.replacement, 1)
		}
		if _, err := Parse(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted unsupported %s configuration", invalid.name)
		}
	}
}

func TestTargetHideValidation(t *testing.T) {
	for _, setting := range []string{"hide = maybe", "hide = 1", "hide ="} {
		input := strings.Replace(minimalConfig, "+ site1\n", "+ site1\n"+setting+"\n", 1)
		if _, err := Parse(strings.NewReader(input)); err == nil {
			t.Errorf("accepted invalid target setting %q", setting)
		}
	}
	input := strings.Replace(minimalConfig, "probe = FPing\n+ site1", "probe = FPing\nhide = yes\n+ site1", 1)
	if _, err := Parse(strings.NewReader(input)); err == nil {
		t.Error("accepted hide on the Targets root")
	}
}

func TestTargetHideSurvivesFiltering(t *testing.T) {
	input := strings.Replace(minimalConfig, "+ site1\n", "+ site1\nhide = yes\n", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	filtered, err := FilterTargets(cfg, []string{"/site1/router$"})
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered.TargetNodes) != 2 || !filtered.TargetNodes[0].Hidden || !filtered.TargetNodes[1].Hidden || !filtered.TargetNodes[1].Measured {
		t.Fatalf("hidden ancestor or selected descendant lost: %#v", filtered.TargetNodes)
	}
}

func TestGeneralCompatibilityOptions(t *testing.T) {
	settings := "concurrentprobes = yes\nchangeprocessnames = no\nchangecgiprogramname = yes\nlinkstyle = relative\ndyndir = /tmp/dyn\nsmokemail = /tmp/smokemail\ntmail = /tmp/tmail\ndisplay_name = Master\n"
	input := strings.Replace(minimalConfig, "*** Database ***", settings+"*** Database ***", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil || len(cfg.Warnings) != 9 {
		t.Fatalf("compatibility settings: warnings=%q err=%v", cfg.Warnings, err)
	}
	for _, invalid := range []string{
		"concurrentprobes = other", "changeprocessnames = maybe", "changecgiprogramname = 1", "linkstyle = other",
	} {
		key := strings.SplitN(invalid, " = ", 2)[0]
		if _, err := Parse(strings.NewReader(strings.Replace(input, settings, invalid+"\n", 1))); err == nil {
			t.Errorf("accepted unsupported %s", key)
		}

	}
}

func TestGeneralSerialProbes(t *testing.T) {
	input := strings.Replace(minimalConfig, "*** Database ***", "concurrentprobes = no\n*** Database ***", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil || !cfg.SerialProbes {
		t.Fatalf("serial configuration: serial=%v err=%v", cfg.SerialProbes, err)
	}
	cfg, err = Parse(strings.NewReader(minimalConfig))
	if err != nil || cfg.SerialProbes {
		t.Fatalf("default configuration changed: serial=%v err=%v", cfg.SerialProbes, err)
	}
}

func TestOffsetConfig(t *testing.T) {
	input := strings.Replace(minimalConfig, "*** Database ***", "offset = 25%\n*** Database ***", 1)
	input = strings.Replace(input, "binary = /usr/bin/fping", "binary = /usr/bin/fping\noffset = random", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil || cfg.Offset != "25%" || cfg.Probes["FPing"].Offset != "random" {
		t.Fatalf("offset config: %+v (%v)", cfg, err)
	}
	for _, invalid := range []string{"-1%", "1.5%", "foo", "18446744073709551616%"} {
		if _, err := Parse(strings.NewReader(strings.Replace(input, "offset = 25%", "offset = "+invalid, 1))); err == nil {
			t.Errorf("accepted offset %q", invalid)
		}
	}
}

func TestRejectUnsupportedConfig(t *testing.T) {
	for _, tc := range []struct {
		name, input string
	}{
		{"incomplete alerts", minimalConfig + "\n*** Alerts ***\n"},
		{"dynamic", strings.Replace(minimalConfig, "router.example.net", "DYNAMIC", 1)},
		{"dynamic suffix", strings.Replace(minimalConfig, "router.example.net", "DYNAMIC123", 1)},
		{"other probe", strings.Replace(minimalConfig, "probe = FPing", "probe = DNS", 1)},
		{"unknown option", strings.Replace(minimalConfig, "binary = /usr/bin/fping", "binary = /usr/bin/fping\nunknown = 1", 1)},
		{"invalid blazemode", strings.Replace(minimalConfig, "binary = /usr/bin/fping", "binary = /usr/bin/fping\nblazemode = yes", 1)},
		{"bad timeout", strings.Replace(minimalConfig, "binary = /usr/bin/fping", "binary = /usr/bin/fping\ntimeout = -1", 1)},
		{"overflow interval", strings.Replace(minimalConfig, "binary = /usr/bin/fping", "binary = /usr/bin/fping\nmininterval = 999999999999", 1)},
		{"bad packet size", strings.Replace(minimalConfig, "binary = /usr/bin/fping", "binary = /usr/bin/fping\npacketsize = 11", 1)},
		{"bad probe step", strings.Replace(minimalConfig, "binary = /usr/bin/fping", "binary = /usr/bin/fping\nstep = 0", 1)},
		{"bad probe pings", strings.Replace(minimalConfig, "binary = /usr/bin/fping", "binary = /usr/bin/fping\npings = 2", 1)},
		{"bad source address", strings.Replace(minimalConfig, "binary = /usr/bin/fping", "binary = /usr/bin/fping\nsourceaddress = 2001:db8::1", 1)},
		{"bad tos", strings.Replace(minimalConfig, "binary = /usr/bin/fping", "binary = /usr/bin/fping\ntos = 0x100", 1)},
		{"bad fwmark", strings.Replace(minimalConfig, "binary = /usr/bin/fping", "binary = /usr/bin/fping\nfwmark = 0", 1)},
		{"missing parent", strings.Replace(minimalConfig, "++ router", "+++ router", 1)},
		{"duplicate target", minimalConfig + "\n+ site1\n"},
		{"path traversal", strings.Replace(minimalConfig, "+ site1", "+ ..", 1)},
		{"missing probe", strings.Replace(minimalConfig, "probe = FPing\n", "", 1)},
		{"relative datadir", strings.Replace(minimalConfig, "/data/smokeping", "data", 1)},
		{"unexpanded placeholder", strings.Replace(minimalConfig, "/data/smokeping", "@prefix@/data", 1)},
		{"unclosed section", strings.Replace(minimalConfig, "*** Targets ***", "*** Targets", 1)},
		{"bad archive", strings.Replace(minimalConfig, "AVERAGE 0.5 1 288", "AVERAGE 1.5 1 288", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(strings.NewReader(tc.input)); err == nil {
				t.Fatal("expected unsupported configuration error")
			}
		})
	}
}

func TestParseDynamicFpingTarget(t *testing.T) {
	sum := md5.Sum([]byte("secret"))
	hash := base64.RawStdEncoding.EncodeToString(sum[:])
	input := strings.Replace(minimalConfig, "router.example.net", "DYNAMIC/"+hash, 1)
	input = strings.Replace(input, "datadir = /data/smokeping", "datadir = /data/smokeping\ndyndir = /data/dynamic", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	target := cfg.Targets[0]
	if !target.Dynamic || target.DynamicSecretHash != hash || target.Host != "DYNAMIC" ||
		cfg.DynamicDir != "/data/dynamic" {
		t.Fatalf("unexpected dynamic target config: target=%+v dyndir=%q", target, cfg.DynamicDir)
	}
	for _, invalid := range []struct {
		name, input string
	}{
		{"missing secret hash", strings.Replace(minimalConfig, "router.example.net", "DYNAMIC", 1)},
		{"malformed secret hash", strings.Replace(minimalConfig, "router.example.net", "DYNAMIC/not-base64", 1)},
		{"unsupported probe", strings.Replace(strings.Replace(minimalConfig, "probe = FPing", "probe = DNS", 1), "router.example.net", "DYNAMIC/"+hash, 1)},
		{"relative dyndir", strings.Replace(strings.Replace(minimalConfig, "datadir = /data/smokeping", "datadir = /data/smokeping\ndyndir = relative", 1), "router.example.net", "DYNAMIC/"+hash, 1)},
	} {
		t.Run(invalid.name, func(t *testing.T) {
			if _, err := Parse(strings.NewReader(invalid.input)); err == nil {
				t.Fatal("accepted unsupported dynamic config")
			}
		})
	}
}
