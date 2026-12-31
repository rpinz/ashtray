package smokeping

import (
	"context"
	"testing"
	"time"
)

func TestMaintenanceReceiverStaleClearWaitsAcrossRestartAndReplay(t *testing.T) {
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	cfg := maintenanceAlertFixture(t, start, end, "https://127.0.0.1:1/hook")
	freshness, err := NewSenderFreshness(start, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Maintenance, err = cfg.Maintenance.WithReceiverAlertFreshness(cfg.Sender, cfg.Target.Path, freshness)
	if err != nil {
		t.Fatal(err)
	}
	now := start.Add(-time.Second)
	open := func() *AlertOutput {
		out := openTestAlert(t, cfg)
		out.maintenanceNow = func() time.Time { return now }
		return out
	}
	out := open()
	defer func() { _ = out.Close() }()
	if err := out.Emit(durableSample(now.Unix(), 1)); err != nil {
		t.Fatal(err)
	}
	now = start
	clear := durableSample(now.Unix(), 0)
	if err := out.Emit(clear); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	out = open()
	now = end
	if err := out.Emit(clear); err != nil {
		t.Fatal(err)
	}
	if err := out.reconcileMaintenanceAt(); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 1 || !out.durable.state.Maintenance.Queued ||
		!out.durable.state.Maintenance.Known {
		t.Fatal("stale/replayed clear changed queued state")
	}
	unknown := durableSample(now.Unix(), 0)
	delete(unknown.Data[0], "loss")
	if err := out.Emit(unknown); err != nil {
		t.Fatal(err)
	}
	if err := out.reconcileMaintenanceAt(); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 1 || out.durable.state.Maintenance.Known {
		t.Fatal("fresh unknown observation caused a clear")
	}
	now = now.Add(time.Second)
	if err := out.Emit(durableSample(now.Unix(), 0)); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 2 || out.durable.state.Maintenance.Queued ||
		out.durable.state.Jobs[1].Maintenance.State != "cleared" {
		t.Fatal("fresh known clear did not reconcile")
	}
	out.retryDelivery(context.Background())
	if len(out.durable.state.Jobs) != 2 {
		t.Fatal("failed delivery lost durable jobs")
	}
}

func TestMaintenanceReceiverClearFreshnessBounds(t *testing.T) {
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	cfg := maintenanceAlertFixture(t, start.Add(-time.Hour), start, "https://127.0.0.1:1/hook")
	cfg.Maintenance.receiverFreshness = map[maintenanceReceiverKey]time.Duration{
		{sender: cfg.Sender, target: cfg.Target.Path}: 3 * time.Minute,
	}
	out := &AlertOutput{config: cfg}
	for _, tc := range []struct {
		name string
		last int64
		want bool
	}{
		{"fresh", start.Add(-179 * time.Second).Unix(), true},
		{"threshold", start.Add(-3 * time.Minute).Unix(), false},
		{"future", start.Add(time.Second).Unix(), false},
		{"missing", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := out.maintenanceRemoteClearFresh(&alertState{Last: tc.last}, start); got != tc.want {
				t.Fatalf("fresh=%v, want %v", got, tc.want)
			}
		})
	}
	cfg.Maintenance.receiverFreshness = nil
	if out.maintenanceRemoteClearFresh(&alertState{Last: start.Unix()}, start) {
		t.Fatal("missing threshold did not fail closed")
	}
}
