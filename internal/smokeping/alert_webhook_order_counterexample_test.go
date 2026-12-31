package smokeping

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestDurableWebhookUncertainClearCanArriveAfterLaterRaise(t *testing.T) {
	var mu sync.Mutex
	var applied []AlertWebhookEvent
	var firstClear AlertWebhookEvent
	clearAttempts := 0
	release := make(chan struct{})
	delayedDone := make(chan struct{})
	var releaseOnce sync.Once
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event AlertWebhookEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Errorf("decode event: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		if event.State == "cleared" {
			clearAttempts++
			if clearAttempts == 1 {
				firstClear = event
				mu.Unlock()
				// The endpoint has accepted work, but reports failure before
				// that work completes. It does not deduplicate event IDs.
				go func() {
					<-release
					mu.Lock()
					applied = append(applied, event)
					mu.Unlock()
					close(delayedDone)
				}()
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		applied = append(applied, event)
		mu.Unlock()
	}))
	defer server.Close()
	defer releaseOnce.Do(func() { close(release) })

	cfg, _ := durableAlertFixture(t, ">0%")
	cfg.Recipients = nil
	cfg.Webhooks = []AlertWebhookConfig{{URL: server.URL}}
	alert := openTestAlert(t, cfg)
	alert.webhookTransport = server.Client().Transport
	for _, sample := range []struct {
		time int64
		loss float64
	}{{100, 1}, {101, 0}} {
		if err := alert.Emit(durableSample(sample.time, sample.loss)); err != nil {
			t.Fatal(err)
		}
		alert.retryDelivery(context.Background())
	}
	if len(alert.durable.state.Jobs) != 1 {
		t.Fatal("uncertain clear must remain queued")
	}
	// This is the ordered queue at window exit: the pre-window clear is
	// followed by a newly enqueued raise for the active detector.
	if err := alert.Emit(durableSample(102, 1)); err != nil {
		t.Fatal(err)
	}
	alert.retryDelivery(context.Background())
	if len(alert.durable.state.Jobs) != 0 {
		t.Fatal("successful retries were not acknowledged")
	}
	releaseOnce.Do(func() { close(release) })
	<-delayedDone
	mu.Lock()
	defer mu.Unlock()
	if len(applied) != 4 ||
		applied[0].State != "raised" || applied[1].State != "cleared" ||
		applied[2].State != "raised" || applied[3].State != "cleared" {
		t.Fatalf("unexpected recipient effects: %+v", applied)
	}
	if firstClear.ID == "" || firstClear.ID != applied[1].ID || firstClear.ID != applied[3].ID {
		t.Fatalf("delayed effect was not the same retried clear: %+v", applied)
	}
}
