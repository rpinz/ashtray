package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestRemoteMaintenanceUsesConfiguredFreshnessThreshold(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "maintenance.json")
	now := time.Now().UTC()
	doc := fmt.Sprintf(`{"enabled":true,"windows":[{"id":"w","start":%q,"end":%q,"targets":["site/a"],"senders":["agent1"],"action":"suppress-notifications"}]}`,
		now.Add(-2*time.Hour).Format(time.RFC3339), now.Add(-time.Hour).Format(time.RFC3339))
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	cfg := remoteMaintenanceFixture(t)
	cfg.RuntimeDir = dir
	source := smokeSourceID("site/a")
	cfg.SmokeRRD["rrd_"+source] = rrd.SmokeConfig{Step: 10}
	cfg.SmokeSenderStaleAfter = 9 * time.Second
	if _, err := LoadLocalMaintenancePauseFromEnvironment(cfg); err == nil {
		t.Fatal("accepted threshold shorter than the effective interval")
	}
	cfg.SmokeSenderStaleAfter = 30 * time.Second
	pause, err := LoadLocalMaintenancePauseFromEnvironment(cfg)
	if err != nil {
		t.Fatal(err)
	}
	alert := cfg.SmokeRemoteAlerts[source]
	alert.Sender = "agent1"
	alert.StateFile = smokeping.AlertStateFile(dir, alert.Sender, alert.Target.Path)
	alert.Maintenance = pause.remoteAlertPlan(alert.Sender, alert.Target.Path)
	out, err := smokeping.NewAlertOutput(context.Background(), alert)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	emit := func(ts time.Time, loss float64) {
		t.Helper()
		msg := message.Message{Type: "fping", TS: float64(ts.Unix()), Data: []map[string]any{{
			"host": alert.Target.Host, "loss": loss, "median": 4.0,
		}}}
		if err := out.Emit(msg); err != nil {
			t.Fatal(err)
		}
	}
	type checkpoint struct {
		Jobs        []json.RawMessage
		Maintenance struct{ Known, Active, Queued bool }
	}
	read := func() checkpoint {
		t.Helper()
		data, err := os.ReadFile(alert.StateFile)
		if err != nil {
			t.Fatal(err)
		}
		var saved checkpoint
		if err := json.Unmarshal(data, &saved); err != nil {
			t.Fatal(err)
		}
		return saved
	}
	emit(now.Add(-60*time.Second), 1)
	emit(now.Add(-40*time.Second), 0)
	if saved := read(); len(saved.Jobs) != 1 || !saved.Maintenance.Queued || !saved.Maintenance.Known {
		t.Fatalf("stale clear was queued: %+v", saved)
	}
	emit(now.Add(-10*time.Second), 0)
	if saved := read(); len(saved.Jobs) != 2 || saved.Maintenance.Queued {
		t.Fatalf("fresh clear was not queued: %+v", saved)
	}
}
