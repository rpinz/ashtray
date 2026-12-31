package app

import (
	"bufio"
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
)

func TestSmokeMedianRuntime(t *testing.T) {
	dir := t.TempDir()
	command := filepath.Join(dir, "fping")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'example.com : 1 4 2 13 -\\n' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	carbon, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer carbon.Close()
	layout := filepath.Join(dir, "layouts.yml")
	if err := os.WriteFile(layout, []byte(`layouts:
  detail:
    type: custom
    layout:
      - height: 50
        cols:
          - width: 12
            graph: {config: smoke, fit: "yes", targets: all}
`), 0600); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`probes:
  - name: latency
    type: fping
    command: %q
    interval: 1s
    smoke_median: true
    output: [vodka, median]
    groups:
      - {name: hosts, hosts: [example.com], default_graph: median}
plugins:
  - name: median
    type: graphite
    graphite_host: 127.0.0.1
    port: %d
    filename: "{source}-{host}-{field}"
    field: median
  - name: vodka
    type: vodka
    apps:
      graphsrv:
        layout_config_file: %q
        graphs:
          median: {type: multitarget, plot_y: median}
          smoke: {type: smoke, id_field: host}
`, command, carbon.Addr().(*net.TCPAddr).Port, layout)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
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
	if err := carbon.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := carbon.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	conn.Close()
	if err != nil || !strings.HasPrefix(line, "ashtray.latency.example_com.median 4 ") {
		t.Fatalf("unexpected Carbon message %q: %v", line, err)
	}
	client := &http.Client{Timeout: time.Second}
	index, err := client.Get("http://" + listener.Addr().String() + "/fragments/targets")
	if err != nil {
		t.Fatal(err)
	}
	indexBody, err := io.ReadAll(index.Body)
	index.Body.Close()
	if err != nil || index.StatusCode != http.StatusOK || !strings.Contains(string(indexBody), "Field: median") ||
		!strings.Contains(string(indexBody), "example.com: 4.00ms") {
		t.Fatalf("unexpected median graph: %d %s: %v", index.StatusCode, indexBody, err)
	}
	response, err := client.Get("http://" + listener.Addr().String() + "/group?source=latency&group=hosts")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), "Smoke latency distribution for example.com") ||
		!strings.Contains(string(body), `class="smoke-layer"`) || !strings.Contains(string(body), `class="smoke-median"`) ||
		!strings.Contains(string(body), "History: median") {
		t.Fatalf("unexpected median dashboard: %d %s: %v", response.StatusCode, body, err)
	}
}
