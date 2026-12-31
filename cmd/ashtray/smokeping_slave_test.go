package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSmokePingSlaveDaemon(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "ashtray")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, output)
	}
	ping := filepath.Join(dir, "fping")
	if err := os.WriteFile(ping, []byte("#!/bin/sh\nprintf 'localhost : 5\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ local
host = localhost
`, filepath.Join(dir, "data"), ping)
	configPath := filepath.Join(dir, "smokeping.conf")
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	received := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			w.WriteHeader(400)
			return
		}
		select {
		case received <- r.FormValue("data"):
		default:
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintln(w, "OK")
	}))
	defer server.Close()
	start := exec.Command(binary, "--smokeping-config", configPath, "--allow-protocol2-http-sender", "--master-url", server.URL,
		"--slave-name", "agent1", "--shared-secret", secret, "start")
	if output, err := start.CombinedOutput(); err != nil {
		t.Fatalf("start: %v: %s", err, output)
	}
	defer func() {
		cmd := exec.Command(binary, "--smokeping-config", configPath, "stop")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("stop: %v: %s", err, output)
		}
	}()
	select {
	case data := <-received:
		if !strings.HasPrefix(data, "/local\t") || !strings.HasSuffix(data, "\tU:0:0.005:0.005") {
			t.Fatalf("unexpected submitted result: %q", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("slave did not submit probe result")
	}
	if _, err := os.Stat(filepath.Join(dir, "data", "local.rrd")); !os.IsNotExist(err) {
		t.Fatalf("slave wrote a local RRD: %v", err)
	}
}
