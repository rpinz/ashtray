package smokeping

import (
	"testing"
	"time"
)

func TestLocalMaintenanceReconcilesAtExpiryWithoutNewSamples(t *testing.T) {
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	cfg := maintenanceAlertFixture(t, start, end, "https://127.0.0.1:1/hook")
	cfg.Sender, cfg.LocalMaintenance = "", true
	var err error
	cfg.Maintenance, err = NewMaintenancePlan(MaintenanceConfig{Enabled: true, Windows: []MaintenanceWindow{{
		ID: "local", Start: start, End: end, Targets: []string{cfg.Target.Path}, Action: MaintenanceSuppressNotifications,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	now := start.Add(-time.Nanosecond)
	out := openTestAlert(t, cfg)
	defer out.Close()
	out.maintenanceNow = func() time.Time { return now }
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	now = start
	if err := out.Emit(durableSample(101, 0)); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 1 || !out.durable.state.Maintenance.Queued {
		t.Fatal("suppressed clear was queued early")
	}
	now = end
	if err := out.reconcileMaintenanceAt(); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 2 || out.durable.state.Jobs[1].Webhook.Event.State != "cleared" ||
		out.durable.state.Jobs[1].Webhook.Event.Sequence != 2 {
		t.Fatal("known recovery did not reconcile at expiry")
	}
}
