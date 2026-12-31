package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestCoordinatedSenderRuntimeStopsBeforeProbeOnLostContact(t *testing.T) {
	dir := t.TempDir()
	cfg := maintenancePauseFixture()
	cfg.RuntimeDir = dir
	source := smokeSourceID("site/a")
	target := cfg.SmokeTargets[source]
	target.Pings = 1
	cfg.SmokeTargets = map[string]smokeping.SlaveTarget{source: target}
	cfg.ProbeOutputs = map[string][]string{source: {"smoke_slave"}}
	marker := filepath.Join(dir, "probed")
	binary := filepath.Join(dir, "fping")
	if err := os.WriteFile(binary, []byte(fmt.Sprintf("#!/bin/sh\ntouch %q\n", marker)), 0700); err != nil {
		t.Fatal(err)
	}
	cfg.Probes = []fping.Probe{{Name: source, Command: binary, Hosts: []string{target.Host},
		Count: 1, Period: 1, Interval: 20 * time.Millisecond}}
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte(strings.Repeat("x", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	cfg.SmokeSlave = &smokeping.SlaveConfig{MasterURL: "https://127.0.0.1:1/smokeping", SlaveName: "agent1",
		SecretFile: secret, CacheDir: dir, Targets: cfg.SmokeTargets}
	now := time.Now().UTC()
	schedule := fmt.Sprintf(`{"enabled":true,"windows":[{"id":"window","start":%q,"end":%q,"targets":["site/a"],"senders":["agent1"],"action":"pause-measurements"}]}`,
		now.Add(-time.Minute).Format(time.RFC3339Nano), now.Add(time.Minute).Format(time.RFC3339Nano))
	path := filepath.Join(dir, "schedule.json")
	if err := os.WriteFile(path, []byte(schedule), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	t.Setenv("ASHTRAY_COORDINATED_SENDER_MAINTENANCE", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := RunReady(ctx, nil, cfg, nil)
	if err == nil || !strings.Contains(err.Error(), "receiver maintenance barrier") {
		t.Fatalf("runtime did not fail closed on lost contact: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("probe ran without receiver acknowledgement: %v", err)
	}
	if _, err := os.Stat(senderMaintenanceStatePath(cfg)); err != nil {
		t.Fatalf("sender intent not persisted: %v", err)
	}
}
