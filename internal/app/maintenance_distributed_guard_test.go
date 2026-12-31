package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestMaintenancePauseRejectsDistributedEmptySchedule(t *testing.T) {
	cfg := maintenancePauseFixture()
	cfg.SmokeSlave = &smokeping.SlaveConfig{SlaveName: "agent1", Targets: cfg.SmokeTargets}
	for _, doc := range []string{
		`{"enabled":false}`,
		`{"enabled":false,"windows":[]}`,
	} {
		if _, err := DecodeLocalMaintenancePause(strings.NewReader(doc), cfg, "agent1"); err == nil ||
			!strings.Contains(err.Error(), "receiver-side gap reconciliation") {
			t.Fatalf("sender accepted unsupported distributed plan: %v", err)
		}
	}
	cfg.SmokeSlave = nil
	cfg.SmokeMaster = &SmokeMasterConfig{Senders: []SmokeMasterSender{{Name: "agent1"}}}
	if _, err := DecodeLocalMaintenancePause(strings.NewReader(`{"enabled":false}`), cfg, ""); err == nil {
		t.Fatal("receiver accepted distributed measurement-pause plan")
	}
}

func TestMaintenanceSenderPauseRejectedWithReceiverSuppression(t *testing.T) {
	path := filepath.Join(t.TempDir(), "maintenance.json")
	suppression := maintenancePauseDocument("suppress-notifications", `["site/a"]`, `["agent1"]`)
	if err := os.WriteFile(path, []byte(suppression), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	receiver, err := LoadLocalMaintenancePauseFromEnvironment(remoteMaintenanceFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	plan := receiver.remoteAlertPlan("agent1", "site/a")
	if plan == nil || !plan.DecisionAt("site/a", "agent1", time.Date(2030, 1, 2, 10, 30, 0, 0, time.UTC)).SuppressNotifications {
		t.Fatal("receiver suppression fixture is inactive")
	}
	sender := maintenancePauseFixture()
	sender.SmokeSlave = &smokeping.SlaveConfig{
		SlaveName: "agent1", MasterURL: "https://receiver.example/smokeping",
		SecretFile: "/etc/ashtray/agent1.secret", Targets: sender.SmokeTargets,
	}
	pause := maintenancePauseDocument("pause-measurements", `["site/a"]`, `["agent1"]`)
	for _, document := range []string{pause, strings.Replace(pause, `"enabled":true`, `"enabled":false`, 1)} {
		if _, err := DecodeLocalMaintenancePause(strings.NewReader(document), sender, "agent1"); err == nil ||
			!strings.Contains(err.Error(), "receiver-side gap reconciliation") {
			t.Fatalf("accepted sender pause: %v", err)
		}
	}
}
