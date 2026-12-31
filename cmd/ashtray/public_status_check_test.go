package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicStatusCheckWithoutStartingProbes(t *testing.T) {
	dir := t.TempDir()
	marker, binary := filepath.Join(dir, "marker"), filepath.Join(dir, "fping")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho called > '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	native, status := filepath.Join(dir, "native.conf"), filepath.Join(dir, "status.json")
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
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(status, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(status, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"targets":[{"alias":"Service","target":"site","loss":{"warning":5,"critical":50}}]}`)
	t.Setenv("ASHTRAY_PUBLIC_STATUS_CONFIG", status)
	if err := run([]string{"--smokeping-config", native, "--check"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("check executed probe: %v", err)
	}
	write(`{"targets":[{"alias":"Service","target":"missing","loss":{"warning":5,"critical":50}}]}`)
	if err := run([]string{"--smokeping-config", native, "--check"}); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("invalid target accepted: %v", err)
	}
}
