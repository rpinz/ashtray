package smokeping

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func webProxyFilterConfig(dataDir, targetSettings string) string {
	return fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ WebProxyFilter
deny_re = (?i)access prohibited
min_interval = 0.1
useragent = test-agent
maxsize = 1024
pings = 4
*** Targets ***
probe = WebProxyFilter
deny_re = access\s+prohibited
timeout = 5
+ group
more_hosts = 127.0.0.1:8080
++ site
host = 127.0.0.1:8081
%s`, dataDir, targetSettings)
}

func TestParseWebProxyFilterProbeDefaultsAndTargetInheritance(t *testing.T) {
	cfg, err := Parse(strings.NewReader(webProxyFilterConfig(t.TempDir(), "")))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Targets) != 1 {
		t.Fatalf("targets = %d, want 1", len(cfg.Targets))
	}
	target := cfg.Targets[0]
	if target.Probe != "WebProxyFilter" || target.WebProxyFilter.DenyRE == nil ||
		target.WebProxyFilter.DenyREText != `access\s+prohibited` ||
		target.WebProxyFilter.Timeout.Seconds() != 5 ||
		target.WebProxyFilter.MinInterval.Seconds() != 0.1 ||
		target.WebProxyFilter.UserAgent != "test-agent" ||
		target.WebProxyFilter.MaxSize != 1024 ||
		len(target.WebProxyFilter.MoreHosts) != 1 ||
		target.WebProxyFilter.MoreHosts[0] != "127.0.0.1:8080" {
		t.Fatalf("incorrect inherited WebProxyFilter options: %+v", target.WebProxyFilter)
	}
	if cfg.Probes["WebProxyFilter"].Pings != 4 {
		t.Fatalf("probe-level pings = %d, want 4", cfg.Probes["WebProxyFilter"].Pings)
	}
}

func TestParseWebProxyFilterOracleDefaults(t *testing.T) {
	config := webProxyFilterConfig(t.TempDir(), "")
	config = strings.Replace(config, "min_interval = 0.1\n", "", 1)
	config = strings.Replace(config, "useragent = test-agent\n", "", 1)
	config = strings.Replace(config, "maxsize = 1024\n", "", 1)
	config = strings.Replace(config, "deny_re = access\\s+prohibited\n", "", 1)
	config = strings.Replace(config, "timeout = 5\n", "", 1)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	options := cfg.Targets[0].WebProxyFilter
	if options.Timeout != 2*time.Second || options.MinInterval != time.Second ||
		options.UserAgent != defaultWebProxyFilterUserAgent || options.MaxSize != 2000 ||
		options.DenyRE == nil || options.DenyREText != `(?i)access prohibited` {
		t.Fatalf("unexpected SmokePing WebProxyFilter defaults: %+v", options)
	}
}

func TestParseWebProxyFilterRejectsUnsupportedBehavior(t *testing.T) {
	for _, test := range []struct {
		name, replace, want string
	}{
		{"probe binary", "min_interval = 0.1", "unsupported WebProxyFilter setting"},
		{"lookbehind", `deny_re = (?i)access prohibited`, "look-around"},
		{"target option", "more_hosts = 127.0.0.1:8080", "Curl settings"},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := webProxyFilterConfig(t.TempDir(), "")
			switch test.name {
			case "probe binary":
				config = strings.Replace(config, "maxsize = 1024", "binary = /bin/true", 1)
			case "lookbehind":
				config = strings.Replace(config, "deny_re = (?i)access prohibited", `deny_re = (?<=access) prohibited`, 1)
			case "target option":
				config = strings.Replace(config, "more_hosts = 127.0.0.1:8080", "agent = unsafe", 1)
			}
			_, err := Parse(strings.NewReader(config))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Parse error = %v, want containing %q", err, test.want)
			}
		})
	}
}

func TestParseWebProxyFilterRequiresEnoughPingSlots(t *testing.T) {
	config := strings.Replace(webProxyFilterConfig(t.TempDir(), ""), "pings = 4\n", "pings = 3\n", 1)
	config = strings.Replace(config, "more_hosts = 127.0.0.1:8080",
		"more_hosts = 127.0.0.1:8080,127.0.0.1:8082,127.0.0.1:8083", 1)
	_, err := Parse(strings.NewReader(config))
	if err == nil || !strings.Contains(err.Error(), "more WebProxyFilter hosts than available pings") {
		t.Fatalf("Parse error = %v", err)
	}
}
