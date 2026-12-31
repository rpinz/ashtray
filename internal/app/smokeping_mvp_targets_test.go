package app

import (
	"path/filepath"
	"testing"
	"time"
)

func TestMVPRequestedTargets(t *testing.T) {
	cfg, err := LoadSmokePingConfig(t.TempDir(), filepath.Join("..", "..", "examples", "go_mvp", "smokeping.conf"))
	if err != nil {
		t.Fatal(err)
	}
	ping := make(map[string]bool)
	for _, probe := range cfg.Probes {
		for _, host := range probe.Hosts {
			ping[host] = probe.ProcessTimeout == 30*time.Second
		}
	}
	for _, host := range []string{"1.1.1.1", "8.8.8.8", "ronpinz.com", "ronpi.nz", "beanops.net", "hi3.me"} {
		if !ping[host] {
			t.Errorf("missing bounded ICMP check for %s", host)
		}
	}
	dns := make(map[string]bool)
	for _, probe := range cfg.SmokeDNSProbes {
		dns[probe.Server] = probe.Lookup == "example.com" && probe.RequireNoError && probe.RequireAnswers == 1
	}
	for _, host := range []string{"1.1.1.1", "8.8.8.8"} {
		if !dns[host] {
			t.Errorf("missing DNS query to %s", host)
		}
	}
	web := make(map[string]bool)
	for _, probe := range cfg.SmokeCurlProbes {
		web[probe.Host] = probe.Options.URLFormat == "https://%host%/" &&
			probe.Options.Follow && probe.Options.FailOnHTTPError
	}
	for _, host := range []string{"ronpinz.com", "ronpi.nz", "beanops.net", "hi3.me"} {
		if !web[host] {
			t.Errorf("missing HTTPS check for %s", host)
		}
	}
}
