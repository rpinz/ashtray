package main

import (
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

func TestDashboardMetricsDaemon(t *testing.T) {
	dir := t.TempDir()
	binary, ping, auth := filepath.Join(dir, "ashtray"), filepath.Join(dir, "fping"), filepath.Join(dir, "auth")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, output)
	}
	for path, content := range map[string]string{
		ping: "#!/bin/sh\nprintf 'localhost : 5\\n' >&2\n",
		auth: "scraper:password\n",
		filepath.Join(dir, "config.yml"): fmt.Sprintf(`probes:
  - name: latency
    type: fping
    command: %q
    interval: 1s
    output: [vodka]
    groups: [{name: hosts, hosts: [localhost]}]
plugins:
  - {name: vodka, type: vodka}
`, ping),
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
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reserved.Addr().String()
	reserved.Close()
	start := exec.Command(binary, "--home", dir, "--dashboard-listen", "127.0.0.1:0", "--metrics-listen", address, "--metrics-auth-file", auth, "start")
	if output, err := start.CombinedOutput(); err != nil {
		t.Fatalf("start: %v: %s", err, output)
	}
	defer func() {
		if output, err := exec.Command(binary, "--home", dir, "stop").CombinedOutput(); err != nil {
			t.Errorf("stop: %v: %s", err, output)
		}
	}()
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	url := "http://" + address + "/metrics"
	response, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unprotected dashboard metrics: %d", response.StatusCode)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		request, _ := http.NewRequest(http.MethodGet, url, nil)
		request.SetBasicAuth("scraper", "password")
		response, err = client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err == nil && response.StatusCode == http.StatusOK && strings.Contains(string(body), "ashtray_dashboard_loss_ratio") &&
			strings.Contains(string(body), `source="latency"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("dashboard metrics missing: %d %s (%v)", response.StatusCode, body, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
