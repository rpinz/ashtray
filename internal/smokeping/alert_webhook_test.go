package smokeping

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
)

func TestAlertWebhookDurableRetryRestartAndEdges(t *testing.T) {
	var mu sync.Mutex
	fail := true
	var events []AlertWebhookEvent
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event AlertWebhookEvent
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&event) != nil {
			t.Error("invalid webhook request")
		}
		if event.ID == "" || r.Header.Get("Idempotency-Key") != event.ID {
			t.Error("missing webhook idempotency key")
		}

		mu.Lock()
		defer mu.Unlock()
		events = append(events, event)
		if fail {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()

	cfg, _ := durableAlertFixture(t, ">0%")
	cfg.Recipients = nil
	cfg.Webhooks = []AlertWebhookConfig{{URL: server.URL + "/?token=secret"}}
	first := openTestAlert(t, cfg)
	first.webhookTransport = server.Client().Transport
	if err := first.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(cfg.StateFile); err != nil || strings.Contains(string(data), "secret") {
		t.Fatalf("endpoint leaked to state: %v", err)
	}
	first.retryDelivery(context.Background())
	second := openTestAlert(t, cfg)
	second.webhookTransport = server.Client().Transport
	if len(second.durable.state.Jobs) != 1 {
		t.Fatal("failed webhook lost across restart")
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	// Side effect followed by a crash before queue checkpoint: replay is allowed.
	if err := second.deliver(second.durable.state.Jobs[0]); err != nil {
		t.Fatal(err)
	}
	third := openTestAlert(t, cfg)
	third.webhookTransport = server.Client().Transport
	third.retryDelivery(context.Background())
	if err := third.Emit(durableSample(101, 0)); err != nil {
		t.Fatal(err)
	}
	third.retryDelivery(context.Background())
	if len(openTestAlert(t, cfg).durable.state.Jobs) != 0 {
		t.Fatal("successful delivery not persisted")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 4 {
		t.Fatalf("got %d deliveries, want failure, duplicate raise, replay and clear", len(events))
	}
	if events[0].ID != events[1].ID || events[1].ID != events[2].ID || events[2].ID == events[3].ID {
		t.Fatal("webhook idempotency keys did not remain stable across retries and change on clear")
	}
	for i, event := range events {
		state, ts := "raised", float64(100)
		if i == 3 {
			state, ts = "cleared", 101
		}
		if event.State != state || event.Alert != "loss" || event.Target != "site/router" ||
			event.Sender != "agent1" || event.Host != "host" || event.Timestamp != ts ||
			len(event.Loss) != 1 || len(event.RTT) != 1 {
			t.Fatalf("unexpected event: %+v", event)
		}
	}
}

func TestAlertWebhookSecurityAndLocalNotifications(t *testing.T) {
	cfg, events := durableAlertFixture(t, ">0%")
	cfg.StateFile = ""
	for _, endpoint := range []string{"http://example.org", "https://u:secret@example.org", "https://example.org/#secret", "https://", "https://bad host"} {
		cfg.Webhooks = []AlertWebhookConfig{{URL: endpoint}}
		if _, err := NewAlertOutput(context.Background(), cfg); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("accepted unsafe endpoint or leaked secret: %v", err)
		}
	}
	var redirected bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/destination" {
			redirected = true
		}
		http.Redirect(w, r, "/destination?token=secret", http.StatusFound)
	}))
	defer server.Close()
	cfg.Webhooks = []AlertWebhookConfig{{URL: server.URL + "/?token=secret"}}
	out := openTestAlert(t, cfg)
	// The production transport must reject the server's self-signed certificate.
	err := out.Emit(message.Message{Type: "fping", Data: durableSample(100, 1).Data})
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("TLS verification failure or secret handling: %v", err)
	}
	if data, err := os.ReadFile(events); err != nil || string(data) != "1\n" {
		t.Fatalf("local command was not delivered: %q, %v", data, err)
	}
	// New output so the raise edge fires again, with the TLS certificate trusted.
	out = openTestAlert(t, cfg)
	out.webhookTransport = server.Client().Transport
	err = out.Emit(message.Message{Type: "fping", Data: durableSample(100, 1).Data})
	if err == nil || !strings.Contains(err.Error(), "302") || strings.Contains(err.Error(), "secret") || redirected {
		t.Fatalf("redirect followed or leaked: %v", err)
	}
}

func TestAlertWebhookLocalRaiseAndClear(t *testing.T) {
	var events []AlertWebhookEvent
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event AlertWebhookEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Error(err)
		}
		events = append(events, event)
	}))
	defer server.Close()
	cfg, _ := durableAlertFixture(t, ">0%")
	cfg.StateFile = ""
	cfg.Recipients = nil
	cfg.Webhooks = []AlertWebhookConfig{{URL: server.URL}}
	out := openTestAlert(t, cfg)
	out.webhookTransport = server.Client().Transport
	for _, sample := range []message.Message{durableSample(100, 1), durableSample(101, 0)} {
		if err := out.Emit(sample); err != nil {
			t.Fatal(err)
		}
	}
	if len(events) != 2 || events[0].State != "raised" || events[1].State != "cleared" ||
		events[0].Loss[0].Value != 100 || events[1].Loss[0].Value != 0 ||
		events[0].Target != "site/router" || events[1].Timestamp != 101 {
		t.Fatalf("unexpected webhook events: %+v", events)
	}
}

func TestAlertWebhookFingerprintAndQueuePressure(t *testing.T) {
	cfg, _ := durableAlertFixture(t, ">0%")
	legacy := openTestAlert(t, cfg)
	if err := legacy.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	// A zero-value webhook configuration must read an existing snapshot unchanged.
	again := openTestAlert(t, cfg)
	if again.durable.state.Last != 100 || len(again.durable.state.Jobs) != 1 {
		t.Fatal("disabled webhooks changed existing state")
	}
	cfg.Webhooks = []AlertWebhookConfig{{URL: "https://example.org/?token=secret"}}
	if _, err := NewAlertOutput(context.Background(), cfg); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("changed configuration accepted or leaked: %v", err)
	}
	cfg.StateFile += ".new"
	out := openTestAlert(t, cfg)
	for i := 0; i < alertQueueLimit-1; i++ {
		out.durable.state.Jobs = append(out.durable.state.Jobs, alertJob{Name: "loss", Command: "/bin/true"})
	}
	if err := out.saveState(out.durable.state); err != nil {
		t.Fatal(err)
	}
	if err := out.Emit(durableSample(100, 1)); err == nil || out.durable.state.Last != 0 || out.previous["loss"] {
		t.Fatal("queue pressure advanced state despite two pending notifications")
	}
	cfg.Webhooks[0].URL = "https://example.org/changed"
	if _, err := NewAlertOutput(context.Background(), cfg); err == nil {
		t.Fatal("changed endpoint accepted with existing queue")
	}
}

func TestAlertWebhookNoDefaultDelivery(t *testing.T) {
	cfg, _ := durableAlertFixture(t, ">0%")
	cfg.Recipients = nil
	out := openTestAlert(t, cfg)
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 0 {
		t.Fatalf("unexpected jobs: %v", out.durable.state.Jobs)
	}
}

func TestAlertWebhookDisabledLegacyFingerprint(t *testing.T) {
	cfg := AlertOutputConfig{
		Target: Target{Path: "site/router", Host: "host", Alerts: []string{"loss"}},
		Alerts: map[string]Alert{"loss": {
			Name: "loss", Type: "loss", Pattern: mustLossPattern(t, ">0%"), EdgeTrigger: true,
		}},
		Recipients: []AlertRecipient{{Command: "/bin/true"}}, Sender: "agent1",
	}
	out := openTestAlert(t, cfg)
	got, err := out.fingerprint()
	if err != nil {
		t.Fatal(err)
	}
	const legacy = "e566bd3dc067e4ffe949ad71faac022c5b01690fac99ea204c7b0a283453050f"
	if got != legacy {
		t.Fatalf("legacy fingerprint changed: %s", got)
	}
}
