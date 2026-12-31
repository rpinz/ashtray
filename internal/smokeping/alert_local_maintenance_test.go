package smokeping

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLocalMaintenanceSequenceAndUnknownAcrossRestart(t *testing.T) {
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	cfg := maintenanceAlertFixture(t, start, end, "https://127.0.0.1:1/hook")
	cfg.Sender = ""
	cfg.LocalMaintenance = true
	var err error
	cfg.Maintenance, err = NewMaintenancePlan(MaintenanceConfig{Enabled: true, Windows: []MaintenanceWindow{{
		ID: "local", Start: start, End: end, Targets: []string{cfg.Target.Path}, Action: MaintenanceSuppressNotifications,
	}}})
	if err != nil {
		t.Fatal(err)
	}

	now := start.Add(-time.Nanosecond)
	open := func() *AlertOutput {
		t.Helper()
		out := openTestAlert(t, cfg)
		out.maintenanceNow = func() time.Time { return now }
		return out
	}
	out := open()
	emit := func(loss, timestamp float64) {
		t.Helper()
		msg := durableSample(100, loss)
		msg.TS = timestamp
		if err := out.Emit(msg); err != nil {
			t.Fatal(err)
		}
	}
	emit(1, 100.25)
	now = start
	unknown := durableSample(100, 0)
	unknown.TS = 100.25
	unknown.Data = nil
	if err := out.Emit(unknown); err != nil {
		t.Fatal(err)
	}
	if out.durable.state.Last != 2 || out.durable.state.Maintenance.Known || len(out.durable.state.Jobs) != 1 {
		t.Fatal("unknown sample was lost or produced a transition")
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	out = open()
	defer func() { _ = out.Close() }()
	now = end
	if err := out.reconcileMaintenanceAt(); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 1 {
		t.Fatal("unknown restart produced a clear")
	}
	emit(0, 100.25)
	emit(1, 99.75)
	if out.durable.state.Last != 4 || len(out.durable.state.Jobs) != 3 {
		t.Fatalf("same-timestamp samples were deduplicated: %+v", out.durable.state.Maintenance)
	}
	for i, job := range out.durable.state.Jobs {
		if job.Webhook.Event.Sequence != []int64{1, 3, 4}[i] || job.Webhook.Event.Timestamp != []float64{100.25, 100.25, 99.75}[i] {
			t.Fatalf("incorrect local event identity: %+v", job.Webhook.Event)
		}
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	out = open()
	out.retryDelivery(context.Background())
	if len(out.durable.state.Jobs) != 3 {
		t.Fatal("failed delivery was discarded")
	}
}

func TestLocalAlertWithoutMaintenanceRemainsEphemeral(t *testing.T) {
	events := make(chan AlertWebhookEvent, 2)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event AlertWebhookEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Error(err)
			return
		}

		events <- event
	}))
	defer server.Close()
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(-time.Hour), now.Add(time.Hour), server.URL)
	cfg.Maintenance, cfg.Sender, cfg.StateFile = nil, "", ""
	out, err := NewAlertOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	out.webhookTransport = server.Client().Transport
	for _, loss := range []float64{1, 0} {
		msg := durableSample(100, loss)
		msg.TS = 100.25
		if err := out.Emit(msg); err != nil {
			t.Fatal(err)
		}
	}
	if out.durable != nil {
		t.Fatal("disabled maintenance enabled durable local state")
	}
	for _, want := range []string{"raised", "cleared"} {
		select {
		case event := <-events:
			if event.State != want || event.Sequence != 0 {
				t.Fatalf("changed default local delivery: %+v", event)
			}
		default:
			t.Fatalf("missing immediate %s notification", want)
		}
	}
}
