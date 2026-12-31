package smokeping

import (
	"testing"
	"time"
)

func TestMaintenanceReceiverFreshnessIsExplicitAndImmutable(t *testing.T) {
	now := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	cfg := maintenanceAlertFixture(t, now, now.Add(time.Hour), "https://127.0.0.1:1/hook")
	cfg.Maintenance.receiverFreshness = nil
	freshness, err := NewSenderFreshnessWithThreshold(now, time.Minute, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Maintenance.WithReceiverAlertFreshness("other", cfg.Target.Path, freshness); err == nil {
		t.Fatal("accepted freshness for an unselected sender")
	}
	if _, err := cfg.Maintenance.WithReceiverAlertFreshness(cfg.Sender, cfg.Target.Path, nil); err == nil {
		t.Fatal("accepted missing freshness threshold")
	}
	updated, err := cfg.Maintenance.WithReceiverAlertFreshness(cfg.Sender, cfg.Target.Path, freshness)
	if err != nil {
		t.Fatal(err)
	}
	key := maintenanceReceiverKey{sender: cfg.Sender, target: cfg.Target.Path}
	if cfg.Maintenance.receiverFreshness[key] != 0 || updated.receiverFreshness[key] != 5*time.Minute {
		t.Fatal("freshness plan copy changed the original or lost the threshold")
	}
}
