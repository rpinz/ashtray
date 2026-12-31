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

func TestSmokePingTCPPingRuntime(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	tcp := filepath.Join(dir, "tcpping")
	script := `#!/bin/sh
if [ "$3" = 1 ] && [ "$4" = localhost ]; then
  echo 'unavailable calibration'
  exit 0
fi
if [ "$3" != 3 ] || [ "$4" != example.net ] || [ "$5" != 443 ]; then exit 3; fi
echo 'example.net : 4 4 4'
`
	if err := os.WriteFile(tcp, []byte(script), 0700); err != nil {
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
+ TCPPing
binary = %s
*** Targets ***
probe = TCPPing
port = 443
+ site
host = example.net
`, filepath.Join(dir, "data"), tcp)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeTCPProbes) != 1 || cfg.SmokeTCPProbes[0].Port != 443 {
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
			t.Fatal("TCPPing RRD update timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	output, err := exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "data", "site.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(output), "U 0 0.004 0.004 0.004 0.004") {
		t.Fatalf("TCPPing RRD update: %s (%v)", output, err)
	}
	address := "http://" + listener.Addr().String() + "/smoke-history?source=" + url.QueryEscape(cfg.SmokeTCPProbes[0].Name) + "&host=example.net"
	response, err := (&http.Client{Timeout: time.Second}).Get(address)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), "Historical smoke latency distribution") {
		t.Fatalf("TCPPing history: %d %s: %v", response.StatusCode, body, err)
	}
}
