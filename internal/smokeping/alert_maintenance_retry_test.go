package smokeping

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestMaintenanceAlertUncertainAttemptRemainsOrderedAcrossRestart(t *testing.T) {
	var mu sync.Mutex
	var events []AlertWebhookEvent
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event AlertWebhookEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		events = append(events, event)
		count := len(events)
		mu.Unlock()
		if count == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	cfg := maintenanceAlertFixture(t, start, end, server.URL)
	now := start.Add(-time.Nanosecond)
	open := func() *AlertOutput {
		out := openTestAlert(t, cfg)
		out.maintenanceNow = func() time.Time { return now }
		out.webhookTransport = server.Client().Transport
		return out
	}
	out := open()
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	out.retryDelivery(context.Background())
	now = start
	if err := out.Emit(durableSample(101, 0)); err != nil {
		t.Fatal(err)
	}
	out.retryDelivery(context.Background())
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	now = end
	out = open()
	defer out.Close()
	if err := out.reconcileMaintenanceAt(); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 2 {
		t.Fatalf("uncertain raise and reconciled clear not retained: %+v", out.durable.state.Jobs)
	}
	out.retryDelivery(context.Background())
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 3 || events[0].State != "raised" || events[1].State != "raised" || events[2].State != "cleared" ||
		events[0].ID == "" || events[0].ID != events[1].ID || events[1].ID == events[2].ID {
		t.Fatalf("unexpected retry/order: %+v", events)
	}
}
