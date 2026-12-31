package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMaintenanceRuntimeModesPauseResumeAndRestart(t *testing.T) {
	for _, mode := range []string{"timed", "serial", "fork", "serial-fork"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			marker := filepath.Join(dir, "calls")
			binary := filepath.Join(dir, "fping")
			script := fmt.Sprintf("#!/bin/sh\nprintf 'call\\n' >> '%s'\nfor host do :; done\nprintf '%%s : 1\\n' \"$host\" >&2\n", marker)
			if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			native := filepath.Join(dir, "native.conf")
			config := fmt.Sprintf(`*** General ***
datadir = %s
offset = 0%%
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 10
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ site
host = 127.0.0.1
`, filepath.Join(dir, "data"), binary)
			if err := os.WriteFile(native, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadSmokePingConfig(dir, native)
			if err != nil {
				t.Fatal(err)
			}
			source := smokeSourceID("site")
			cfg.SmokeRRD = nil
			cfg.ProbeOutputs[source] = []string{"vodka"}
			cfg.SmokeSchedules = nil
			cfg.Probes[0].Interval = 30 * time.Millisecond
			if mode == "serial" || mode == "serial-fork" {
				cfg.SmokeSerialSchedule = &SmokeSchedule{Step: 40 * time.Millisecond}
			}
			if mode == "fork" || mode == "serial-fork" {
				cfg.perlForkBatches = []perlForkBatchConfig{{family: "FPing", forks: 1, step: 40 * time.Millisecond,
					targets: []perlForkTargetConfig{{name: source, pings: 1}}}}
			}
			authFile := filepath.Join(dir, "auth")
			if err := os.WriteFile(authFile, []byte("user:secret\n"), 0600); err != nil {
				t.Fatal(err)
			}
			cfg.DashboardAuthFile = authFile
			now := time.Now()
			end := now.Add(1500 * time.Millisecond)
			document := fmt.Sprintf(`{"enabled":true,"windows":[{"id":"w","start":%q,"end":%q,"targets":["site"],"action":"pause-measurements"}]}`,
				now.Add(-time.Hour).UTC().Format(time.RFC3339Nano), end.UTC().Format(time.RFC3339Nano))
			schedule := filepath.Join(dir, "maintenance.json")
			if err := os.WriteFile(schedule, []byte(document), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("ASHTRAY_MAINTENANCE_FILE", schedule)
			start := func() (string, func()) {
				t.Helper()
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(context.Background())
				done, ready := make(chan error, 1), make(chan struct{})
				go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
				select {
				case <-ready:
				case err := <-done:
					cancel()
					t.Fatalf("runtime startup: %v", err)
				case <-time.After(5 * time.Second):
					cancel()
					t.Fatal("startup timeout")
				}
				return "http://" + listener.Addr().String(), func() {
					cancel()
					if err := <-done; err != nil {
						t.Errorf("runtime stop: %v", err)
					}
				}
			}
			url, stop := start()
			client := &http.Client{Timeout: time.Second}
			defer client.CloseIdleConnections()
			check := func(auth bool, path string) (int, string) {
				t.Helper()
				req, _ := http.NewRequest(http.MethodGet, url+path, nil)
				if auth {
					req.SetBasicAuth("user", "secret")
				}
				res, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				body, err := io.ReadAll(res.Body)
				if err != nil {
					t.Fatal(err)
				}
				return res.StatusCode, string(body)
			}
			if status, _ := check(false, "/maintenance"); status != http.StatusUnauthorized {
				t.Fatalf("unauthenticated status=%d", status)
			}
			if status, body := check(true, "/maintenance"); status != http.StatusOK || !strings.Contains(body, "Measurement pause scheduled") {
				t.Fatalf("maintenance page: status=%d %s", status, body)
			}
			time.Sleep(120 * time.Millisecond)
			if data, err := os.ReadFile(marker); err == nil {
				t.Fatalf("probe ran during window: %q", data)
			} else if !os.IsNotExist(err) {
				t.Fatal(err)
			}
			sampleCount := func() int {
				t.Helper()
				status, body := check(true, "/graph_data?source="+source+".targets&targets=all")
				var graph struct {
					Data [][]json.RawMessage `json:"data"`
				}
				if status != http.StatusOK || json.Unmarshal([]byte(body), &graph) != nil {
					t.Fatalf("graph data: status=%d %s", status, body)
				}
				count := 0
				for _, series := range graph.Data {
					count += len(series)
				}
				return count
			}
			if count := sampleCount(); count != 0 {
				t.Fatalf("paused probe fabricated %d samples", count)
			}
			stop()
			url, stop = start()
			defer func() { stop() }()
			if data, err := os.ReadFile(marker); err == nil {
				t.Fatalf("restart ran paused probe: %q", data)
			} else if !os.IsNotExist(err) {
				t.Fatal(err)
			}
			deadline := end.Add(3 * time.Second)
			for {
				data, err := os.ReadFile(marker)
				if err == nil && len(data) != 0 {
					if time.Now().Before(end) {
						t.Fatal("probe ran before window end")
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("probe did not resume: %v", err)
				}
				time.Sleep(20 * time.Millisecond)
			}
			for sampleCount() == 0 {
				if time.Now().After(deadline) {
					t.Fatal("resumed probe did not emit a sample")
				}
				time.Sleep(20 * time.Millisecond)
			}
			if status, body := check(true, "/maintenance"); status != http.StatusOK || !strings.Contains(body, "No active pause window") {
				t.Fatalf("post-window page: status=%d %s", status, body)
			}
			if mode == "timed" {
				stop()
				stop = func() {}
				if err := os.Unsetenv("ASHTRAY_MAINTENANCE_FILE"); err != nil {
					t.Fatal(err)
				}
				url, stop = start()
				if status, _ := check(true, "/maintenance"); status != http.StatusNotFound {
					t.Fatalf("unconfigured maintenance route: status=%d", status)
				}
			}
		})
	}
}

func TestMaintenanceRuntimeRejectsBeforeProbePreflight(t *testing.T) {
	cfg := maintenancePauseFixture()
	cfg.Probes[0].Command = "/definitely/missing"
	path := filepath.Join(t.TempDir(), "maintenance.json")
	if err := os.WriteFile(path, []byte(maintenancePauseDocument("suppress-notifications", `["site/a"]`, `[]`)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	if err := RunReady(context.Background(), nil, cfg, nil); err == nil || !strings.Contains(err.Error(), "maintenance") {
		t.Fatalf("invalid schedule was not rejected before preflight: %v", err)
	}
}
