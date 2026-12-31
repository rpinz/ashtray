package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/publicstatus"
)

func TestPublicStatusNativeRuntimeIsolation(t *testing.T) {
	if _, err := os.Stat("/bin/rrdtool"); err != nil {
		t.Skip("rrdtool is required")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ping := filepath.Join(dir, "fping")
	config := filepath.Join(dir, "smokeping.conf")
	status := filepath.Join(dir, "status.json")
	auth := filepath.Join(dir, "auth")
	for path, content := range map[string]string{
		ping:   "#!/bin/sh\nprintf 'localhost : 1 3\\n' >&2\n",
		auth:   "viewer:password\n",
		status: `{"targets":[{"alias":"Public service","target":"private/router","loss":{"warning":5,"critical":50},"entry_confirmations":1,"recovery_confirmations":1}]}`,
		config: fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 2
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ private
++ router
host = localhost
`, filepath.Join(dir, "data"), ping),
	} {
		mode := os.FileMode(0600)
		if path == ping {
			mode = 0700
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ASHTRAY_PUBLIC_STATUS_CONFIG", status)
	cfg, err := LoadSmokePingConfig(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DashboardAuthFile = auth
	for name, store := range cfg.SmokeRRD {
		store.Command = "/bin/rrdtool"
		cfg.SmokeRRD[name] = store
	}
	selections, err := loadPublicStatusConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = publicstatus.EnsureStateDir(cfg.RuntimeDir, selections[0].config)
	if err != nil {
		info, _ := os.Stat(cfg.RuntimeDir)
		t.Fatalf("prepare public status checkpoint in %s (%v): %v", cfg.RuntimeDir, info.Mode(), err)
	}
	statePath, err := publicstatus.StatePath(cfg.RuntimeDir, selections[0].config)
	if err != nil {
		t.Fatal(err)
	}
	detector, err := publicstatus.Open(statePath, selections[0].config, time.Now())
	if err != nil {
		t.Fatalf("open public status checkpoint: %v", err)
	}
	if err := detector.Close(); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done, ready := make(chan error, 1), make(chan struct{})
	go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatalf("startup: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("startup timeout")
	}
	client := &http.Client{Timeout: 4 * time.Second}
	defer client.CloseIdleConnections()
	url := "http://" + listener.Addr().String()
	for _, path := range []string{"/", "/smoke-history", "/fragments/status-summary", "/status/", "/status/private", "/status%2Fprivate", "/metrics"} {
		resp, err := client.Get(url + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("private path %s returned %d", path, resp.StatusCode)
		}
	}
	for _, path := range []string{"/ui/view.js", "/ui/view.css"} {
		resp, err := client.Get(url + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || len(body) == 0 || strings.Contains(string(body), "private/router") {
			t.Fatalf("public asset %s: status=%d err=%v", path, resp.StatusCode, err)
		}
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		resp, err := client.Get(url + "/status")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		text := string(body)
		if resp.StatusCode != http.StatusOK || !strings.Contains(text, "Public service") ||
			strings.Contains(text, "private/router") || strings.Contains(text, "localhost") ||
			strings.Contains(text, smokeSourceID("private/router")) {
			t.Fatalf("public response exposed data or missed alias: %d %s", resp.StatusCode, text)
		}
		if strings.Contains(text, "Status: <strong>healthy</strong>") &&
			strings.Contains(text, `aria-label="Latency over the last 24 hours`) &&
			strings.Contains(text, `aria-label="Loss over the last 24 hours`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("status never became healthy: %s", text)
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, path := range []string{"/", "/fragments/status-summary"} {
		req, err := http.NewRequest(http.MethodGet, url+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("viewer", "password")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "Healthy: 1") ||
			!strings.Contains(string(body), "Only targets selected for the public status page") {
			t.Fatalf("private summary %s: %d %s", path, resp.StatusCode, body)
		}
	}
}
