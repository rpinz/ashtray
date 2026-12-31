package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestMaintenanceReceiverCheckValidatesWithoutProbeExecution(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker")
	binary := filepath.Join(dir, "fping")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho called > '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	webhook := filepath.Join(dir, "webhook")
	if err := os.WriteFile(webhook, []byte("https://127.0.0.1:1/hook\n"), 0600); err != nil {
		t.Fatal(err)
	}
	native := filepath.Join(dir, "native.conf")
	content := fmt.Sprintf(`*** General ***
datadir = %s
alert_webhook_file = %s
	sendmail = /bin/true
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 10
*** Probes ***
+ FPing
binary = %s
*** Alerts ***
to = |/bin/true,ops@example.test
from = alerts@example.test
edgetrigger = yes
+ loss
type = loss
pattern = >0%%
comment = packet loss
*** Targets ***
probe = FPing
nomasterpoll = yes
slaves = agent1
alerts = loss
+ site
host = does-not-resolve.invalid
`, dir, webhook, binary)
	if err := os.WriteFile(native, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	schedule := filepath.Join(dir, "maintenance.json")
	raw := `{"enabled":true,"windows":[{"id":"w","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z","targets":["site"],"senders":["agent1"],"action":"suppress-notifications"}]}`
	if err := os.WriteFile(schedule, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", schedule)
	args := []string{"--smokeping-config", native, "--receiver-listen", "127.0.0.1:0",
		"--receiver-peer", "agent1=" + filepath.Join(dir, "not-read"), "--check"}
	if err := run(args); err != nil {
		t.Fatalf("receiver check: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("--check executed probe: %v", err)
	}
}
