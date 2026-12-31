package smokeping

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
)

func maintenanceAlertFixture(t *testing.T, start, end time.Time, endpoint string) AlertOutputConfig {
	t.Helper()
	cfg, _ := durableAlertFixture(t, ">0%")
	cfg.Recipients = nil
	cfg.Webhooks = []AlertWebhookConfig{{URL: endpoint}}
	plan, err := NewMaintenancePlan(MaintenanceConfig{Enabled: true, Windows: []MaintenanceWindow{{
		ID: "w", Start: start, End: end, Targets: []string{cfg.Target.Path}, Senders: []string{cfg.Sender},
		Action: MaintenanceSuppressNotifications,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	plan.receiverFreshness = map[maintenanceReceiverKey]time.Duration{
		{sender: cfg.Sender, target: cfg.Target.Path}: 100 * 365 * 24 * time.Hour,
	}
	cfg.Maintenance = plan
	return cfg
}

func TestMaintenanceAlertBoundariesRestartAndUnknown(t *testing.T) {
	var mu sync.Mutex
	var events []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event AlertWebhookEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Error(err)
			return
		}
		mu.Lock()
		events = append(events, event.State)
		mu.Unlock()
	}))
	defer server.Close()
	snapshotEvents := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), events...)
	}
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	cfg := maintenanceAlertFixture(t, start, end, server.URL)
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
	now = start
	out.retryDelivery(context.Background())
	if err := out.deliver(out.durable.state.Jobs[0]); !errors.Is(err, errMaintenanceDeliveryDeferred) {
		t.Fatalf("final delivery gate failed: %v", err)
	}
	if len(snapshotEvents()) != 0 || len(out.durable.state.Jobs) != 1 {
		t.Fatal("pre-window pending raise escaped window")
	}
	if err := out.Emit(durableSample(101, 0)); err != nil {
		t.Fatal(err)
	}
	unknown := durableSample(102, 0)
	delete(unknown.Data[0], "loss")
	if err := out.Emit(unknown); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	out = open()
	defer out.Close()
	if err := out.Emit(unknown); err != nil {
		t.Fatal(err)
	}
	now = end
	if err := out.reconcileMaintenanceAt(); err != nil {
		t.Fatal(err)
	}
	out.retryDelivery(context.Background())
	if got := snapshotEvents(); len(got) != 1 || got[0] != "raised" {
		t.Fatalf("unknown recovery generated a clear: %v", got)
	}
	if err := out.Emit(durableSample(103, 0)); err != nil {
		t.Fatal(err)
	}
	out.retryDelivery(context.Background())
	if got := snapshotEvents(); len(got) != 2 || got[1] != "cleared" {
		t.Fatalf("known fresh recovery did not clear: %v", got)
	}
}

func TestMaintenanceAlertWorkerReconcilesAtExpiryWithoutSamples(t *testing.T) {
	events := make(chan string, 4)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event AlertWebhookEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			t.Error(err)
			return
		}
		events <- event.State
	}))
	defer server.Close()
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(-time.Hour), now.Add(1200*time.Millisecond), server.URL)
	out := openTestAlert(t, cfg)
	out.webhookTransport = server.Client().Transport
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { out.RunDelivery(ctx); close(done) }()
	defer func() { cancel(); <-done; _ = out.Close() }()
	select {
	case event := <-events:
		t.Fatalf("delivery during window: %s", event)
	case <-time.After(150 * time.Millisecond):
	}
	select {
	case event := <-events:
		if event != "raised" {
			t.Fatalf("unexpected event %s", event)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not reconcile at window expiry")
	}
}

func TestMaintenanceAlertRestartKeepsQueuedOrderAndDeduplicatesReplay(t *testing.T) {
	events := make(chan AlertWebhookEvent, 4)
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
	start, end := now.Add(time.Second), now.Add(2*time.Second)
	cfg := maintenanceAlertFixture(t, start, end, server.URL)
	out := openTestAlert(t, cfg)
	out.webhookTransport = server.Client().Transport
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Until(start) + 10*time.Millisecond)
	if err := out.Emit(durableSample(101, 0)); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	out = openTestAlert(t, cfg)
	out.webhookTransport = server.Client().Transport
	if err := out.Emit(durableSample(101, 0)); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 1 {
		t.Fatal("journal replay duplicated the queued raise")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { out.RunDelivery(ctx); close(done) }()
	defer func() { cancel(); <-done; _ = out.Close() }()
	select {
	case event := <-events:
		t.Fatalf("pre-window job delivered inside window: %s", event.State)
	case <-time.After(150 * time.Millisecond):
	}
	for _, want := range []string{"raised", "cleared"} {
		select {
		case event := <-events:
			if event.State != want {
				t.Fatalf("got %s, want %s", event.State, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("missing %s after window exit", want)
		}
	}
}

func TestMaintenanceAlertRejectsUnsafeMigrationAndConfigChange(t *testing.T) {
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(-time.Hour), now.Add(time.Hour), "https://example.test/hook")
	first := openTestAlert(t, cfg)
	if _, err := NewAlertOutput(context.Background(), cfg); err == nil {
		t.Fatal("accepted simultaneous owner")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	without := cfg
	without.Maintenance = nil
	if _, err := NewAlertOutput(context.Background(), without); err == nil {
		t.Fatal("accepted maintenance state without schedule")
	}
	changed := cfg
	changed.Webhooks = []AlertWebhookConfig{{URL: "https://other.example.test/hook"}}
	if _, err := NewAlertOutput(context.Background(), changed); err == nil {
		t.Fatal("accepted changed destination")
	}
}

func TestMaintenanceAlertRefusesNonemptyLegacyStateAndMissingCheckpoint(t *testing.T) {
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(-time.Hour), now.Add(time.Hour), "https://example.test/hook")
	legacy := cfg
	legacy.Maintenance = nil
	out := openTestAlert(t, legacy)
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAlertOutput(context.Background(), cfg); err == nil {
		t.Fatal("accepted nonempty legacy state")
	}
	fresh := maintenanceAlertFixture(t, now.Add(-time.Hour), now.Add(time.Hour), "https://example.test/hook")
	out = openTestAlert(t, fresh)
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(fresh.StateFile); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAlertOutput(context.Background(), fresh); err == nil {
		t.Fatal("silently recreated missing maintenance checkpoint")
	}
}

func TestMaintenanceAlertRejectsUnsupportedDetectors(t *testing.T) {
	now := time.Now().UTC()
	base := maintenanceAlertFixture(t, now.Add(-time.Hour), now.Add(time.Hour), "https://example.test/hook")
	for _, mode := range []string{"non-edge", "priority", "unknown", "not-unknown", "startup", "wildcard", "gap-unknown", "too-many-webhooks", "recipient"} {
		t.Run(mode, func(t *testing.T) {
			cfg := base
			cfg.Alerts = map[string]Alert{"loss": base.Alerts["loss"]}
			alert := cfg.Alerts["loss"]
			switch mode {
			case "non-edge":
				alert.EdgeTrigger = false
			case "priority":
				alert.Priority = 1
			case "unknown":
				alert.Pattern, _ = CompilePattern("loss", "==U")
			case "not-unknown":
				alert.Pattern, _ = CompilePattern("loss", ">0%,!=U")
			case "startup":
				alert.Pattern, _ = CompilePattern("loss", "==S,>0%")
			case "wildcard":
				alert.Pattern, _ = CompilePattern("loss", "==*,>0%")
			case "gap-unknown":
				alert.Pattern, _ = CompilePattern("loss", ">0%,*2*,==U")
			case "too-many-webhooks":
				for i := 0; i < 8; i++ {
					cfg.Webhooks = append(cfg.Webhooks, AlertWebhookConfig{URL: fmt.Sprintf("https://other%d.example.test", i)})
				}
			case "recipient":
				cfg.Recipients = []AlertRecipient{{Command: "/bin/true", Email: "ops@example.test"}}
			}
			cfg.Alerts["loss"] = alert
			if _, err := NewAlertOutput(context.Background(), cfg); err == nil {
				t.Fatal("accepted unsupported maintenance detector")
			}
		})
	}
}

func TestMaintenanceAlertReceiverJournalReplayAfterCommit(t *testing.T) {
	command, err := exec.LookPath("rrdtool")
	if err != nil {
		t.Skip("rrdtool unavailable")
	}
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(time.Hour), now.Add(2*time.Hour), "https://example.test/hook")
	cfg.Webhooks = append(cfg.Webhooks, AlertWebhookConfig{URL: "https://other.example.test/hook"})
	dir := t.TempDir()
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: command,
		Filename: filepath.Join(dir, "remote.rrd"), Step: 1, Pings: 1,
		Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	output := openTestAlert(t, cfg)
	failAfterCommit := true
	masterCfg := MasterConfig{SlaveName: "agent1", Secret: []byte("secret"), JournalFile: filepath.Join(dir, "journal"), AllowProtocol2HTTP: true,
		Targets: map[string]*rrd.SmokeOutput{"site/router": store}, Pings: map[string]int{"site/router": 1}}
	masterCfg.DurableUpdate = func(_ string, ts int64, values []string) error {
		msg, err := RemoteAlertMessage("remote", "host", ts, values)
		if err == nil {
			err = output.Emit(msg)
		}
		if err == nil && failAfterCommit {
			return errors.New("injected crash after alert commit")
		}
		return err
	}
	master, err := NewMaster(masterCfg)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(master)
	ts := time.Now().Unix() - 10
	record := fmt.Sprintf("/site/router\t%d\tU:1:U:U", ts)
	if got := masterRequest(t, server.URL+"/smokeping", record, "secret"); got != http.StatusConflict {
		t.Fatalf("committed alert unexpectedly acknowledged journal: %d", got)
	}
	if len(output.durable.state.Jobs) != 2 || output.durable.state.Last != ts {
		t.Fatal("alert state was not committed before injected failure")
	}
	server.Close()
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	output = openTestAlert(t, cfg)
	defer output.Close()
	failAfterCommit = false
	master, err = NewMaster(masterCfg)
	if err != nil {
		t.Fatal(err)
	}
	server = httptest.NewServer(master)
	defer server.Close()
	if got := masterRequest(t, server.URL+"/smokeping", record, "secret"); got != http.StatusOK {
		t.Fatalf("journal replay: %d", got)
	}
	if len(output.durable.state.Jobs) != 2 || output.durable.state.Last != ts {
		t.Fatal("journal replay duplicated committed transition")
	}
}
