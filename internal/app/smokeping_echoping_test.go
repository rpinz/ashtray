package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSmokePingEchoPingRuntime(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	for _, mode := range []string{"EchoPing", "EchoPingHttp", "EchoPingHttps", "EchoPingIcp", "EchoPingSmtp", "EchoPingPlugin", "EchoPingDNS", "EchoPingLDAP", "EchoPingWhois"} {
		t.Run(mode, func(t *testing.T) {
			testSmokePingEchoPingRuntime(t, rrdtool, mode)
		})
	}
}

func testSmokePingEchoPingRuntime(t *testing.T, rrdtool, mode string) {
	t.Helper()
	dir := t.TempDir()
	binary := filepath.Join(dir, "echoping")
	script := "#!/bin/sh\nprintf 'Elapsed time: 0.001 seconds\\nElapsed time: 0.002 seconds\\nElapsed time: 0.003 seconds\\n'\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config")
	options := ""
	switch mode {
	case "EchoPingIcp":
		options = "url = http://example.org/"
	case "EchoPingPlugin":
		options = "plugin = random"
	case "EchoPingDNS":
		options = "dns_request = example.org"
	case "EchoPingWhois":
		options = "whois_request = example.org"
	}
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ %s
binary = %s
*** Targets ***
probe = %s
%s
+ site
host = localhost
`, filepath.Join(dir, "data"), mode, binary, mode, options)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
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
			t.Fatal("EchoPing RRD update timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	output, err := exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "data", "site.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(output), "U 0 0.002 0.001 0.002 0.003") {
		t.Fatalf("EchoPing RRD update: %s (%v)", output, err)
	}
	checkSmokeHistoryEndpoints(t, listener, cfg.SmokeEchoPingProbes[0].Name, "localhost")
}
