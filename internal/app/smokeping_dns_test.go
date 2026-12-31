package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSmokePingDNSRuntime(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	dig := filepath.Join(dir, "dig")
	if err := os.WriteFile(dig, []byte("#!/bin/sh\n[ \"$1\" = '@ns.example' ] && [ \"$2\" = 'www.example' ] || exit 3\necho ';; Query time: 4 msec'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ DNS
binary = %s
*** Targets ***
probe = DNS
lookup = www.example
server = ns.example
+ site
host = resolver.example
`, filepath.Join(dir, "data"), dig)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeDNSProbes) != 1 || len(cfg.Probes) != 0 {
		t.Fatalf("unexpected probe configuration: %#v", cfg)
	}
	marker := instrumentSmokeRRD(t, &cfg, rrdtool, dir)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, listener, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("DNS RRD update timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	output, err := exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "data", "site.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(output), "U 0 0.004 0.004 0.004 0.004") {
		t.Fatalf("DNS RRD update: %s (%v)", output, err)
	}
	checkSmokeHistoryEndpoints(t, listener, cfg.SmokeDNSProbes[0].Name, "resolver.example")
}

func instrumentSmokeRRD(t *testing.T, cfg *Config, rrdtool, dir string) string {
	t.Helper()
	marker := filepath.Join(dir, "rrd-updated")
	wrapper := filepath.Join(dir, "rrd-wrapper")
	script := fmt.Sprintf("#!/bin/sh\n%q \"$@\"\nstatus=$?\nif [ \"$status\" -eq 0 ] && [ \"$1\" = update ]; then : > %q; : > \"$2.updated\"; fi\nexit \"$status\"\n", rrdtool, marker)
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for name, store := range cfg.SmokeRRD {
		store.Command = wrapper
		cfg.SmokeRRD[name] = store
	}
	return marker
}

func checkSmokeHistoryEndpoints(t *testing.T, listener net.Listener, source, host string) {
	t.Helper()
	client := &http.Client{Timeout: time.Second}
	query := url.Values{"source": {source}, "host": {host}}
	medianQuery := url.Values{"source": {source}, "host": {host}, "field": {"median"}}
	for _, endpoint := range []struct {
		path, text string
	}{
		{"/history?" + medianQuery.Encode(), "History: " + host + " / median"},
		{"/smoke-history?" + query.Encode(), "Historical smoke latency distribution"},
	} {
		response, err := client.Get("http://" + listener.Addr().String() + endpoint.path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), endpoint.text) {
			t.Fatalf("history: %d %s: %v", response.StatusCode, body, err)
		}
	}
}
