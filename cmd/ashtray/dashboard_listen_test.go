package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDashboardListenArguments(t *testing.T) {
	for _, args := range [][]string{
		{"--dashboard-listen"},
		{"--dashboard-listen="},
		{"--dashboard-listen", "not-an-address", "start"},
		{"--dashboard-listen", "127.0.0.1:7021", "serve"},
		{"--dashboard-listen", "127.0.0.1:7021", "stop"},
		{"--smokeping-config", "unused", "--dashboard-listen", "127.0.0.1:7021", "--check"},
		{"--smokeping-config", "unused", "--dashboard-listen", "not-an-address", "start"},
		{"--smokeping-config", "unused", "--dashboard-listen", "127.0.0.1:7021", "stop"},
		{"--smokeping-config", "unused", "--dashboard-listen", "127.0.0.1:7021", "--master-url", "http://example.test", "start"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "--dashboard-listen") {
			t.Errorf("arguments %q: expected dashboard-listen error, got %v", args, err)
		}

	}
}

func TestDashboardListenRequiresEnabledDashboard(t *testing.T) {
	dir := t.TempDir()
	config := `probes:
  - {name: ping, type: fping, output: [metrics], groups: [{name: hosts, hosts: [localhost]}]}
plugins:
  - {name: metrics, type: prometheus, port: 0}
`
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	err := run([]string{"--home", dir, "--dashboard-listen", "127.0.0.1:0", "start"})
	if err == nil || !strings.Contains(err.Error(), "--dashboard-listen requires an enabled dashboard") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDashboardAuthArguments(t *testing.T) {
	for _, args := range [][]string{
		{"--dashboard-auth-file"},
		{"--dashboard-auth-file="},
		{"--dashboard-auth-file", "unused", "stop"},
		{"--dashboard-auth-file", "unused", "--smokeping-config", "unused", "--check"},
		{"--dashboard-auth-file", "unused", "--master-url", "https://example.test", "start"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "--dashboard-auth-file") {
			t.Errorf("arguments %q: expected dashboard-auth-file error, got %v", args, err)
		}
	}
}

func TestMVPSmokePingConfiguration(t *testing.T) {
	if err := run([]string{"--smokeping-config", "../../examples/go_mvp/smokeping.conf", "--check"}); err != nil {
		t.Fatal(err)
	}
}
