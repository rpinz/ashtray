package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSmokeRRDConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, probeType, count, pings, extra string
		wantErr                              string
	}{
		{"valid", "fping", "5", "5", "", ""},
		{"count mismatch", "fping", "5", "4", "", "does not match"},
		{"wrong type", "command", "5", "5", "", "requires fping"},
		{"unsupported option", "fping", "5", "5", "    unknown: true\n", "unsupported option"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			config := fmt.Sprintf(`probes:
  - name: latency
    type: %s
    count: %s
    command: echo
    groups: [{name: hosts, hosts: [localhost]}]
    output: [store]
plugins:
  - name: store
    type: smokeping_rrd
    filename: "{host}.rrd"
    step: 10
    pings: %s
    archives: ["RRA:AVERAGE:0.5:1:100"]
%s`, tc.probeType, tc.count, tc.pings, tc.extra)
			if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(dir)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || cfg.SmokeRRD["store"].Pings != 5 {
				t.Fatalf("unexpected config %#v: %v", cfg.SmokeRRD, err)
			}
		})
	}
}

func TestSmokeRRDRuntime(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	fping := filepath.Join(dir, "fping")
	if err := os.WriteFile(fping, []byte("#!/bin/sh\nprintf 'host : 9 2 4 - -\\n' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`probes:
  - name: latency
    type: fping
    command: %q
    count: 5
    interval: 1m
    groups: [{name: hosts, hosts: [host]}]
    output: [store, vodka]
plugins:
  - name: store
    type: smokeping_rrd
    command: %q
    filename: "{host}.rrd"
    step: 10
    pings: 5
    archives: ["RRA:AVERAGE:0.5:1:100"]
  - {name: vodka, type: vodka}
`, fping, rrdtool)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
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
	path := filepath.Join(dir, "host.rrd")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("smokeping RRD update timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	data, err := exec.Command(rrdtool, "lastupdate", path).CombinedOutput()
	if err != nil || !strings.Contains(string(data), "U 2 0.004 U 0.002 0.004 0.009 U") {
		t.Fatalf("smokeping RRD not updated: %s: %v", data, err)
	}
	client := &http.Client{Timeout: time.Second}
	for _, field := range []string{"median", "loss"} {
		for {
			response, err := client.Get("http://" + listener.Addr().String() + "/history?source=latency&host=host&field=" + field)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err == nil && response.StatusCode == http.StatusOK && strings.Contains(string(body), "History: host / "+field) {
				break
			}
			if response.StatusCode != http.StatusNotFound || time.Now().After(deadline) {
				t.Fatalf("%s history: %d %s: %v", field, response.StatusCode, body, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}
