package smokeping

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMaintenanceFanoutPartialDeliveryRestartAndBoundaries(t *testing.T) {
	type delivery struct {
		path  string
		event AlertWebhookEvent
	}
	var mu sync.Mutex
	var deliveries []delivery
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event AlertWebhookEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		deliveries = append(deliveries, delivery{r.URL.Path, event})
		count := len(deliveries)
		mu.Unlock()
		if count == 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	snapshot := func() []delivery {
		mu.Lock()
		defer mu.Unlock()
		return append([]delivery(nil), deliveries...)
	}
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	cfg := maintenanceAlertFixture(t, start, end, server.URL+"/one")
	cfg.Webhooks = append(cfg.Webhooks, AlertWebhookConfig{URL: server.URL + "/two"})
	now := start.Add(-time.Nanosecond)
	open := func() *AlertOutput {
		t.Helper()
		out := openTestAlert(t, cfg)
		out.maintenanceNow = func() time.Time { return now }
		out.webhookTransport = server.Client().Transport
		return out
	}
	out := open()
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 2 || !out.durable.state.Maintenance.Queued {
		t.Fatal("complete raise fanout was not committed")
	}
	out.retryDelivery(context.Background())
	if len(out.durable.state.Jobs) != 1 || out.durable.state.Jobs[0].Webhook.Index != 1 {
		t.Fatal("partial delivery did not retain the second destination")
	}
	now = start
	if err := out.Emit(durableSample(101, 0)); err != nil {
		t.Fatal(err)
	}
	out.retryDelivery(context.Background())
	if len(snapshot()) != 2 || len(out.durable.state.Jobs) != 1 {
		t.Fatal("delivery or fanout escaped suppression")
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	out = open()
	defer out.Close()
	if err := out.Emit(durableSample(101, 0)); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 1 {
		t.Fatal("replayed sample duplicated jobs")
	}
	now = end
	if err := out.reconcileMaintenanceAt(); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 3 || out.durable.state.Maintenance.Queued {
		t.Fatal("complete clear fanout was not committed behind the pending raise")
	}
	out.retryDelivery(context.Background())
	got := snapshot()
	want := []struct{ path, state string }{
		{"/one", "raised"}, {"/two", "raised"}, {"/two", "raised"},
		{"/one", "cleared"}, {"/two", "cleared"},
	}
	if len(got) != len(want) {
		t.Fatalf("deliveries: %+v", got)
	}
	for i := range want {
		if got[i].path != want[i].path || got[i].event.State != want[i].state {
			t.Fatalf("delivery %d: %+v", i, got[i])
		}
	}
	if got[1].event.ID == "" || got[1].event.ID != got[2].event.ID {
		t.Fatal("uncertain delivery did not retain its idempotency key")
	}
}

func TestMaintenanceFanoutDefaultBehaviorUnchanged(t *testing.T) {
	count := make(chan string, 2)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count <- r.URL.Path
	}))
	defer server.Close()
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(-time.Hour), now.Add(time.Hour), server.URL+"/one")
	cfg.Webhooks = append(cfg.Webhooks, AlertWebhookConfig{URL: server.URL + "/two"})
	cfg.Maintenance = nil
	out := openTestAlert(t, cfg)
	out.webhookTransport = server.Client().Transport
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	out.retryDelivery(context.Background())
	for _, path := range []string{"/one", "/two"} {
		select {
		case got := <-count:
			if got != path {
				t.Fatalf("got %q, want %q", got, path)
			}
		default:
			t.Fatalf("missing delivery to %s", path)
		}
	}
	data, err := os.ReadFile(cfg.StateFile)
	if err != nil || strings.Contains(string(data), `"Maintenance"`) {
		t.Fatalf("disabled maintenance changed checkpoint format: %v", err)
	}
}

func TestMaintenanceFanoutAllEightWebhooks(t *testing.T) {
	paths := make(chan string, 8)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths <- r.URL.Path
	}))
	defer server.Close()
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(time.Hour), now.Add(2*time.Hour), server.URL+"/0")
	for i := 1; i < 8; i++ {
		cfg.Webhooks = append(cfg.Webhooks, AlertWebhookConfig{URL: fmt.Sprintf("%s/%d", server.URL, i)})
	}
	out := openTestAlert(t, cfg)
	defer out.Close()
	out.webhookTransport = server.Client().Transport
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 8 {
		t.Fatal("eight-destination fanout was incomplete")
	}
	out.retryDelivery(context.Background())
	for i := 0; i < 8; i++ {
		select {
		case got := <-paths:
			if want := fmt.Sprintf("/%d", i); got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		default:
			t.Fatalf("missing destination %d", i)
		}
	}
}

func TestMaintenanceFanoutQueueLimitIsAtomic(t *testing.T) {
	for _, tc := range []struct {
		name       string
		firstIndex int
		wantJobs   int
		wantErr    bool
	}{
		{"exact capacity", 2, 1024, false},
		{"insufficient capacity", 1, 1022, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			cfg := maintenanceAlertFixture(t, now.Add(time.Hour), now.Add(2*time.Hour), "https://one.example.test/hook")
			cfg.Webhooks = append(cfg.Webhooks, AlertWebhookConfig{URL: "https://two.example.test/hook"},
				AlertWebhookConfig{URL: "https://three.example.test/hook"})
			out := openTestAlert(t, cfg)
			state := out.durable.state
			makeJob := func(index int, kind string) alertJob {
				return alertJob{Name: "loss", Webhook: &alertWebhookJob{Index: index, Event: AlertWebhookEvent{
					Alert: "loss", State: kind, Target: cfg.Target.Path, Host: cfg.Target.Host, Sender: cfg.Sender,
				}}}
			}
			for i := tc.firstIndex; i < 3; i++ {
				state.Jobs = append(state.Jobs, makeJob(i, "cleared"))
			}
			for group := 0; group < 340; group++ {
				kind := "raised"
				if group%2 == 1 {
					kind = "cleared"
				}
				for i := 0; i < 3; i++ {
					state.Jobs = append(state.Jobs, makeJob(i, kind))
				}
			}
			if err := out.saveState(state); err != nil {
				t.Fatal(err)
			}
			if err := out.Close(); err != nil {
				t.Fatal(err)
			}
			out = openTestAlert(t, cfg)
			err := out.Emit(durableSample(100, 1))
			if (err != nil) != tc.wantErr {
				t.Fatalf("emit error=%v", err)
			}
			if len(out.durable.state.Jobs) != tc.wantJobs ||
				out.durable.state.Maintenance.Queued == tc.wantErr {
				t.Fatalf("partially appended or advanced queued state: %+v", out.durable.state.Maintenance)
			}
			if err := out.Close(); err != nil {
				t.Fatal(err)
			}
			out = openTestAlert(t, cfg)
			defer out.Close()
			if len(out.durable.state.Jobs) != tc.wantJobs ||
				(out.durable.state.Last == 0) != tc.wantErr {
				t.Fatalf("unexpected checkpoint after queue limit: last=%d jobs=%d", out.durable.state.Last, len(out.durable.state.Jobs))
			}
		})
	}
}

func TestMaintenanceFanoutSizeLimitDoesNotPoisonExistingQueue(t *testing.T) {
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(time.Hour), now.Add(2*time.Hour), "https://one.example.test/hook")
	for i := 0; i < 7; i++ {
		cfg.Webhooks = append(cfg.Webhooks, AlertWebhookConfig{URL: fmt.Sprintf("https://other%d.example.test/hook", i)})
	}
	alert := cfg.Alerts["loss"]
	alert.Comment = strings.Repeat("x", 1100000)
	cfg.Alerts["loss"] = alert
	out := openTestAlert(t, cfg)
	defer out.Close()
	out.durable.state.Maintenance = &maintenanceAlertState{Known: true, Active: true}
	out.durable.state.Last = 100
	if err := out.reconcileMaintenanceAt(); !errors.Is(err, errAlertStateLimit) {
		t.Fatalf("expected size limit: %v", err)
	}
	if out.durable.err != nil || len(out.durable.state.Jobs) != 0 || out.durable.state.Maintenance.Queued {
		t.Fatal("size limit poisoned state or partially advanced the fanout")
	}
}

func TestMaintenanceFanoutSizeBackpressureDrains(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(time.Hour), now.Add(2*time.Hour), server.URL+"/one")
	cfg.Webhooks = append(cfg.Webhooks, AlertWebhookConfig{URL: server.URL + "/two"}, AlertWebhookConfig{URL: server.URL + "/three"})
	alert := cfg.Alerts["loss"]
	alert.Comment = strings.Repeat("x", 1500000)
	cfg.Alerts["loss"] = alert
	out := openTestAlert(t, cfg)
	defer out.Close()
	out.webhookTransport = server.Client().Transport
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	if err := out.Emit(durableSample(101, 0)); !errors.Is(err, errAlertStateLimit) {
		t.Fatalf("expected size backpressure, got %v", err)
	}
	if out.durable.err != nil || len(out.durable.state.Jobs) != 3 || out.durable.state.Last != 100 || !out.durable.state.Maintenance.Queued {
		t.Fatal("size backpressure advanced or poisoned state")
	}
	out.retryDelivery(context.Background())
	if len(out.durable.state.Jobs) != 0 {
		t.Fatal("existing jobs did not drain")
	}
	if err := out.Emit(durableSample(101, 0)); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 3 || out.durable.state.Last != 101 || out.durable.state.Maintenance.Queued {
		t.Fatal("clear fanout did not commit after draining")
	}
}

func TestMaintenanceMultiSampleUnknownAcrossRestart(t *testing.T) {
	events := make(chan string, 8)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event AlertWebhookEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Error(err)
			return
		}
		events <- event.State
	}))
	defer server.Close()
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	cfg := maintenanceAlertFixture(t, start, end, server.URL+"/one")
	cfg.Webhooks = append(cfg.Webhooks, AlertWebhookConfig{URL: server.URL + "/two"})
	alert := cfg.Alerts["loss"]
	var err error
	alert.Pattern, err = CompilePattern("loss", ">0%,>0%")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Alerts["loss"] = alert
	now := start.Add(-time.Second)
	open := func() *AlertOutput {
		t.Helper()
		out := openTestAlert(t, cfg)
		out.maintenanceNow = func() time.Time { return now }
		out.webhookTransport = server.Client().Transport
		return out
	}
	out := open()
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	if out.durable.state.Maintenance.Known || len(out.durable.state.Jobs) != 0 {
		t.Fatal("incomplete startup history was treated as known")
	}
	if err := out.Emit(durableSample(101, 1)); err != nil {
		t.Fatal(err)
	}
	out.retryDelivery(context.Background())
	for i := 0; i < 2; i++ {
		if got := <-events; got != "raised" {
			t.Fatalf("got %s, want raised", got)
		}
	}
	now = start
	if err := out.Emit(durableSample(102, 0)); err != nil {
		t.Fatal(err)
	}
	unknown := durableSample(103, 0)
	delete(unknown.Data[0], "loss")
	if err := out.Emit(unknown); err != nil {
		t.Fatal(err)
	}
	if out.durable.state.Maintenance.Known {
		t.Fatal("unknown sample was treated as known")
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	out = open()
	defer out.Close()
	now = end
	if err := out.reconcileMaintenanceAt(); err != nil {
		t.Fatal(err)
	}
	if err := out.Emit(durableSample(104, 0)); err != nil {
		t.Fatal(err)
	}
	if out.durable.state.Maintenance.Known || len(out.durable.state.Jobs) != 0 {
		t.Fatal("unknown aging out too early produced a clear")
	}
	if err := out.Emit(durableSample(105, 0)); err != nil {
		t.Fatal(err)
	}
	if !out.durable.state.Maintenance.Known || len(out.durable.state.Jobs) != 2 {
		t.Fatal("fully known recovery did not enqueue a complete clear")
	}
	out.retryDelivery(context.Background())
	for i := 0; i < 2; i++ {
		if got := <-events; got != "cleared" {
			t.Fatalf("got %s, want cleared", got)
		}
	}
}

func TestMaintenanceFanoutRejectsReorderedDestinations(t *testing.T) {
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(-time.Hour), now.Add(time.Hour), "https://one.example.test/hook")
	cfg.Webhooks = append(cfg.Webhooks, AlertWebhookConfig{URL: "https://two.example.test/hook"})
	out := openTestAlert(t, cfg)
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Webhooks = []AlertWebhookConfig{cfg.Webhooks[1], cfg.Webhooks[0]}
	if _, err := NewAlertOutput(context.Background(), cfg); err == nil {
		t.Fatal("accepted reordered webhook destinations")
	}
}

func TestMaintenanceRejectsIncompleteFanoutOnRestore(t *testing.T) {
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(time.Hour), now.Add(2*time.Hour), "https://one.example.test/hook")
	cfg.Webhooks = append(cfg.Webhooks, AlertWebhookConfig{URL: "https://two.example.test/hook"})
	out := openTestAlert(t, cfg)
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	state := out.durable.state
	state.Jobs = state.Jobs[:1]
	if err := out.saveState(state); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAlertOutput(context.Background(), cfg); err == nil {
		t.Fatal("accepted partial fanout ending before the final webhook")
	}
}
