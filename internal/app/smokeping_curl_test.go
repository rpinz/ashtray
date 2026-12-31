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

func TestSmokePingCurlRuntime(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	curl := filepath.Join(dir, "curl")
	script := `#!/bin/sh
printf 'ready\nTime: 0.008000 DNS time: 0.004000 Redirect time: 0.000000\n'
`
	if err := os.WriteFile(curl, []byte(script), 0700); err != nil {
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
+ Curl
binary = %s
*** Targets ***
probe = Curl
urlformat = http://%%host%%/
expect = ready
+ site
host = example.net
`, filepath.Join(dir, "data"), curl)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeCurlProbes) != 1 || cfg.SmokeCurlProbes[0].Options.Expect != "ready" {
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
			t.Fatal("Curl RRD update timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	output, err := exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "data", "site.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(output), "U 0 0.004 0.004 0.004 0.004") {
		t.Fatalf("Curl RRD update: %s (%v)", output, err)
	}
	address := "http://" + listener.Addr().String() + "/smoke-history?source=" + url.QueryEscape(cfg.SmokeCurlProbes[0].Name) + "&host=example.net"
	response, err := (&http.Client{Timeout: time.Second}).Get(address)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), "Historical smoke latency distribution") {
		t.Fatalf("Curl history: %d %s: %v", response.StatusCode, body, err)
	}
}
