package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingWebProxyFilterBootstrap(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "sender-test" {
			t.Errorf("unexpected user agent: %q", r.UserAgent())
		}
		_, _ = fmt.Fprint(w, "access denied")
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ WebProxyFilter
deny_re = denied
min_interval = 0
useragent = sender-test
maxsize = 4000
*** Targets ***
probe = WebProxyFilter
slaves = agent1
+ first
host = %s
timeout = 3
more_hosts = %s
+ second
host = %s
deny_re = access
pings = 4
`, filepath.Join(dir, "data"), host, host, host)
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
	if len(cfg.SmokeWebProxyFilterProbes) != 2 || cfg.SmokeWebProxyFilterProbes[0].Options.DenyREText != "denied" ||
		cfg.SmokeWebProxyFilterProbes[0].Options.Timeout != 3*time.Second ||
		len(cfg.SmokeWebProxyFilterProbes[0].Options.MoreHosts) != 1 ||
		cfg.SmokeWebProxyFilterProbes[0].Options.MoreHosts[0] != host ||
		cfg.SmokeWebProxyFilterProbes[1].Options.DenyREText != "access" || cfg.SmokeWebProxyFilterProbes[1].Count != 4 {
		t.Fatalf("unexpected WebProxyFilter bootstrap: %+v", cfg.SmokeWebProxyFilterProbes)
	}
	for _, probe := range cfg.SmokeWebProxyFilterProbes {
		msg, err := probe.Once(context.Background())
		if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
			t.Fatalf("WebProxyFilter result: %+v (%v)", msg, err)
		}
	}
	for _, change := range []func(*smokeping.SenderWebProxyFilterConfig){
		func(c *smokeping.SenderWebProxyFilterConfig) { c.DenyREText = "denied\nbinary = /bin/sh" },
		func(c *smokeping.SenderWebProxyFilterConfig) { c.DenyREText = "(?=unsupported)" },
		func(c *smokeping.SenderWebProxyFilterConfig) { c.MoreHosts = []string{"localhost,localhost"} },
		func(c *smokeping.SenderWebProxyFilterConfig) {
			c.MoreHosts = []string{"localhost", "localhost", "localhost"}
		},
		func(c *smokeping.SenderWebProxyFilterConfig) { c.Timeout = 500 * time.Millisecond },
		func(c *smokeping.SenderWebProxyFilterConfig) { c.MinInterval = -1 },
		func(c *smokeping.SenderWebProxyFilterConfig) { c.MaxSize = 0 },
		func(c *smokeping.SenderWebProxyFilterConfig) { c.UserAgent = "agent\ninvalid" },
	} {
		assignment := assignments[0]
		settings := *assignment.Config
		options := *settings.WebProxyFilter
		settings.WebProxyFilter = &options
		assignment.Config = &settings
		change(&options)
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
			t.Errorf("accepted invalid WebProxyFilter settings %+v", options)
		}
	}
	for _, interval := range []time.Duration{0, 100000001, 999999999, 1001000001, 24 * time.Hour} {
		assignment := assignments[0]
		settings := *assignment.Config
		options := *settings.WebProxyFilter
		options.MinInterval = interval
		settings.WebProxyFilter, assignment.Config = &options, &settings
		cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment})
		if err != nil || len(cfg.SmokeWebProxyFilterProbes) != 1 || cfg.SmokeWebProxyFilterProbes[0].Options.MinInterval != interval {
			t.Errorf("WebProxyFilter interval %s did not round-trip: %v", interval, err)
		}
	}
	mismatch := assignments[1]
	settings := *mismatch.Config
	options := *settings.WebProxyFilter
	options.MinInterval = time.Second
	settings.WebProxyFilter, mismatch.Config = &options, &settings
	if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignments[0], mismatch}); err == nil {
		t.Error("accepted inconsistent WebProxyFilter probe defaults")
	}
}
