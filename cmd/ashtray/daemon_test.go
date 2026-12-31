package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDaemonLifecycle(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "ashtray")
	build := exec.Command("go", "build", "-o", binary, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, output)
	}

	ping := filepath.Join(dir, "fping")
	if err := os.WriteFile(ping, []byte("#!/bin/sh\nprintf 'example.com : 5\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`ashtray:
  pidfile: custom
probes:
  - name: latency
    type: fping
    command: %q
    output: [vodka]
    groups:
      - hosts: [example.com]
plugins:
  - name: vodka
    type: vodka
    plugins:
      - type: flask
        bind: 127.0.0.1:0
`, ping)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(action string) (string, error) {
		cmd := exec.Command(binary, "--home", dir, action)
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	if output, err := run("start"); err != nil {
		t.Fatalf("start: %v: %s", err, output)
	}
	defer run("stop")
	pidPath := filepath.Join(dir, "custom.pid")
	first, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	if output, err := run("start"); err == nil || !strings.Contains(output, "locked") {
		t.Fatalf("duplicate start: %v: %s", err, output)
	}
	if output, err := run("restart"); err != nil {
		t.Fatalf("restart: %v: %s", err, output)
	}
	second, err := os.ReadFile(pidPath)
	if err != nil || string(first) == string(second) {
		t.Fatalf("restart did not replace PID: %q %q %v", first, second, err)
	}
	if output, err := run("stop"); err != nil {
		t.Fatalf("stop: %v: %s", err, output)
	}
	if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
		t.Fatalf("pidfile remains after stop: %v", err)
	}
	if output, err := run("stop"); err == nil {
		t.Fatalf("stopping an absent daemon succeeded: %s", output)
	}
	if err := os.Remove(ping); err != nil {
		t.Fatal(err)
	}
	if output, err := run("start"); err == nil || !strings.Contains(output, "executable") {
		t.Fatalf("start with missing executable: %v: %s", err, output)
	}
}
