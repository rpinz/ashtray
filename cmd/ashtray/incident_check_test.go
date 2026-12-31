package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestIncidentCheckValidatesWithoutExecution(t *testing.T) {
	dir := t.TempDir()
	trace := filepath.Join(dir, "trace")
	marker := filepath.Join(dir, "executed")
	if err := os.WriteFile(trace, []byte("#!/bin/sh\necho executed > '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	native := filepath.Join(dir, "native.conf")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 1
AVERAGE 0.5 1 10
*** Probes ***
+ FPing
binary = %s
*** Alerts ***
to = |/bin/true
from = alerts@example.test
edgetrigger = yes
+ loss
type = loss
pattern = >0%%
comment = loss
*** Targets ***
probe = FPing
alerts = loss
+ router
host = does-not-resolve.invalid
`, dir, trace)
	if err := os.WriteFile(native, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	auth := filepath.Join(dir, "auth")
	if err := os.WriteFile(auth, []byte("viewer:secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(auth, 0600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "incident.json")
	base := map[string]any{"executable": trace, "vantage": "edge1", "targets": []string{"router"},
		"timeout": "5s", "dns_timeout": "1s", "cooldown": "1m", "concurrent": 1, "history": 4, "hops": 5}
	writeConfig := func(data map[string]any) {
		t.Helper()
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(config, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(config, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig(base)
	t.Setenv("ASHTRAY_INCIDENT_TRACE_CONFIG", config)
	t.Setenv("ASHTRAY_INCIDENT_TRACE_VANTAGE", "edge1")
	var lookups atomic.Int32
	previousResolver := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		lookups.Add(1)
		return nil, fmt.Errorf("unexpected lookup")
	}}
	defer func() { net.DefaultResolver = previousResolver }()
	args := []string{"--smokeping-config", native, "--dashboard-auth-file", auth, "--check"}
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"--smokeping-config", native, "--check"}); err == nil || !strings.Contains(err.Error(), "authenticated dashboard") {
		t.Fatalf("missing auth: %v", err)
	}
	for name, mutate := range map[string]func(map[string]any){
		"unknown target": func(m map[string]any) { m["targets"] = []string{"missing"} },
		"vantage":        func(m map[string]any) { m["vantage"] = "elsewhere" },
		"executable":     func(m map[string]any) { m["executable"] = "relative" },
		"cooldown":       func(m map[string]any) { m["cooldown"] = "1s" },
		"unknown key":    func(m map[string]any) { m["credential"] = "unwanted" },
	} {
		t.Run(name, func(t *testing.T) {
			values := make(map[string]any, len(base))
			for key, value := range base {
				values[key] = value
			}
			mutate(values)
			writeConfig(values)
			if err := run(args); err == nil {
				t.Fatal("invalid incident configuration accepted")
			}
		})
	}
	writeConfig(base)
	if err := os.WriteFile(native, []byte(strings.Replace(text, "alerts = loss\n", "", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(args); err == nil || !strings.Contains(err.Error(), "no routed local detector") {
		t.Fatalf("missing detector: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("--check executed traceroute: %v", err)
	}
	if lookups.Load() != 0 {
		t.Fatal("--check attempted DNS")
	}
}

func TestIncidentEnvironmentRejectsUnsupportedModesBeforeNetwork(t *testing.T) {
	t.Setenv("ASHTRAY_INCIDENT_TRACE_CONFIG", "/not/read")
	t.Setenv("ASHTRAY_INCIDENT_TRACE_VANTAGE", "edge1")
	for _, args := range [][]string{
		{"--smokeping-config", "unused", "--master-url", "https://invalid.invalid", "--slave-name", "edge", "--shared-secret", "unused", "--auto-config", "start"},
		{"--home", "unused", "serve"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "incident diagnostics require") {
			t.Fatalf("unsupported mode: %v", err)
		}
	}
}
