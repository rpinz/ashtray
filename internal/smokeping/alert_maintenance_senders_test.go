package smokeping

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestMaintenanceExplicitSenderGroupKeepsIndependentState(t *testing.T) {
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	first := maintenanceAlertFixture(t, start, end, "https://127.0.0.1:1/hook")
	var err error
	first.Maintenance, err = NewMaintenancePlan(MaintenanceConfig{Enabled: true, Windows: []MaintenanceWindow{{
		ID: "group", Start: start, End: end, Targets: []string{first.Target.Path},
		Senders: []string{"agent1", "agent2"}, Action: MaintenanceSuppressNotifications,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	first.Maintenance.receiverFreshness = map[maintenanceReceiverKey]time.Duration{
		{sender: "agent1", target: first.Target.Path}: 100 * 365 * 24 * time.Hour,
		{sender: "agent2", target: first.Target.Path}: 100 * 365 * 24 * time.Hour,
	}
	second := first
	second.Sender = "agent2"
	second.StateFile = filepath.Join(filepath.Dir(first.StateFile), "agent2.json")
	other := second
	other.Sender = "agent3"
	if _, err := NewAlertOutput(context.Background(), other); err == nil {
		t.Fatal("accepted a sender outside the explicit group")
	}
	now := start
	a, b := openTestAlert(t, first), openTestAlert(t, second)
	a.maintenanceNow, b.maintenanceNow = func() time.Time { return now }, func() time.Time { return now }
	defer func() { _ = a.Close(); _ = b.Close() }()
	if err := a.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	unknown := durableSample(100, 0)
	delete(unknown.Data[0], "loss")
	if err := b.Emit(unknown); err != nil {
		t.Fatal(err)
	}
	now = end
	if err := a.reconcileMaintenanceAt(); err != nil {
		t.Fatal(err)
	}
	if err := b.reconcileMaintenanceAt(); err != nil {
		t.Fatal(err)
	}
	if len(a.durable.state.Jobs) != 1 || len(b.durable.state.Jobs) != 0 || b.durable.state.Maintenance.Known {
		t.Fatal("sender state or notification queue leaked across identities")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a = openTestAlert(t, first)
	a.maintenanceNow = func() time.Time { return now }
	if err := a.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	if len(a.durable.state.Jobs) != 1 {
		t.Fatal("sender replay duplicated or lost the queued notification")
	}
}
