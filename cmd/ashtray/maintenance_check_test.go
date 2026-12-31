package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMaintenanceCheckValidatesWithoutProbeExecution(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker")
	binary := filepath.Join(dir, "fping")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho called > '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}

	native := filepath.Join(dir, "native.conf")
	content := fmt.Sprintf(`*** General ***
datadir = %s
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
host = does-not-resolve.invalid
`, dir, binary)
	if err := os.WriteFile(native, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "schedule.json")
	write := func(action string) {
		t.Helper()
		raw := fmt.Sprintf(`{"enabled":true,"windows":[{"id":"w","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z","targets":["site"],"action":%q}]}`, action)
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("pause-measurements")
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	if err := run([]string{"--smokeping-config", native, "--check"}); err != nil {
		t.Fatal(err)
	}
	write("suppress-notifications")
	if err := run([]string{"--smokeping-config", native, "--check"}); err == nil || !strings.Contains(err.Error(), "no local alert") {
		t.Fatalf("unsupported suppression accepted: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("--check executed probe: %v", err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", "relative.json")
	if err := run([]string{"--smokeping-config", native, "--check"}); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("relative schedule accepted: %v", err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"--smokeping-config", native, "--check"}); err == nil || !strings.Contains(err.Error(), "owner-private") {
		t.Fatalf("insecure schedule accepted: %v", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	write("pause-measurements")
	t.Setenv("ASHTRAY_INCIDENT_TRACE_CONFIG", "disabled")
	if err := run([]string{"--smokeping-config", native, "--check"}); err == nil || !strings.Contains(err.Error(), "incident tracing") {
		t.Fatalf("incident diagnostics conflict accepted: %v", err)
	}
	if err := run([]string{"--smokeping-config", native, "--master-url", "https://example.invalid", "--check"}); err == nil || !strings.Contains(err.Error(), "standalone local") {
		t.Fatalf("sender mode accepted: %v", err)
	}
	if err := run([]string{"--smokeping-config", native, "--receiver-listen", "127.0.0.1:0", "--check"}); err == nil {
		t.Fatalf("receiver mode accepted: %v", err)
	}
}
