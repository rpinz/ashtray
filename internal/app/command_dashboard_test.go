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
)

func TestCommandDashboardRuntime(t *testing.T) {
	dir := t.TempDir()
	command := filepath.Join(dir, "command")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'host: %s\\nmin: 1\\navg: 2\\nmax: 3\\ncnt: 3\\nloss: 0\\ndata: [1, 2, 3]\\n' \"$1\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`probes:
  - name: custom
    type: command
    command: '%s {host}'
    interval: 1s
    output: [vodka]
    groups:
      - name: targets
        hosts: [{host: example.com, name: Example, color: red}]
plugins:
  - {name: vodka, type: vodka}
`, command)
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
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(5 * time.Second)
	var lastBody string
	for {
		response, err := client.Get("http://" + listener.Addr().String() + "/fragments/live")
		if err == nil {
			body, readErr := io.ReadAll(response.Body)
			response.Body.Close()
			lastBody = string(body)
			if readErr == nil && response.StatusCode == http.StatusOK && strings.Contains(string(body), "Example") &&
				strings.Contains(string(body), "2.00 ms") && strings.Contains(string(body), "--target-color: red") {
				break
			}
		}
		select {
		case err := <-done:
			done <- err
			t.Fatalf("runtime stopped: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("command result did not appear in dashboard: %s", lastBody)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
