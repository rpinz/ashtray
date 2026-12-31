package smokeping

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMaintenanceMixedRecipientsPartialRetryRestartAndUnknown(t *testing.T) {
	for _, local := range []bool{false, true} {
		name := "receiver"
		if local {
			name = "local"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "calls")
			mail := filepath.Join(dir, "mail")
			fail := filepath.Join(dir, "fail")
			if err := os.WriteFile(fail, nil, 0600); err != nil {
				t.Fatal(err)
			}
			command, sendmail := filepath.Join(dir, "command"), filepath.Join(dir, "sendmail")
			if err := os.WriteFile(command, []byte(fmt.Sprintf("#!/bin/sh\nprintf 'command:%%s\\n' \"$6\" >> '%s'\n", log)), 0700); err != nil {
				t.Fatal(err)
			}
			script := fmt.Sprintf("#!/bin/sh\nprintf 'email\\n' >> '%s'\ncat >> '%s'\nif [ -f '%s' ]; then rm '%s'; exit 1; fi\n", log, mail, fail, fail)
			if err := os.WriteFile(sendmail, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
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
			start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
			end := start.Add(time.Hour)
			cfg := maintenanceAlertFixture(t, start, end, server.URL)
			cfg.Recipients = []AlertRecipient{{Command: command}}
			cfg.Target.Recipients = []AlertRecipient{{Email: "ops@example.test"}}
			cfg.From, cfg.Sendmail = "alerts@example.test", sendmail
			alert := cfg.Alerts["loss"]
			alert.Recipients = []AlertRecipient{{Email: "other@example.test"}}
			cfg.Alerts["loss"] = alert
			if local {
				cfg.Sender, cfg.LocalMaintenance = "", true
				var err error
				cfg.Maintenance, err = NewMaintenancePlan(MaintenanceConfig{Enabled: true, Windows: []MaintenanceWindow{{
					ID: "local", Start: start, End: end, Targets: []string{cfg.Target.Path}, Action: MaintenanceSuppressNotifications,
				}}})
				if err != nil {
					t.Fatal(err)
				}
			}
			now := start.Add(-time.Nanosecond)
			open := func() *AlertOutput {
				t.Helper()
				out := openTestAlert(t, cfg)
				out.maintenanceNow = func() time.Time { return now }
				out.webhookTransport = server.Client().Transport
				return out
			}
			out := open()
			defer func() { _ = out.Close() }()
			if err := out.Emit(durableSample(100, 1)); err != nil {
				t.Fatal(err)
			}
			if len(out.durable.state.Jobs) != 3 || !out.durable.state.Maintenance.Queued {
				t.Fatal("mixed fanout was not committed atomically")
			}
			for i, job := range out.durable.state.Jobs {
				if job.Maintenance == nil || job.Maintenance.Index != i || job.Maintenance.Count != 3 || job.Maintenance.State != "raised" {
					t.Fatalf("invalid transition metadata: %+v", job.Maintenance)
				}
			}
			out.retryDelivery(context.Background())
			if len(out.durable.state.Jobs) != 2 || len(out.durable.state.Jobs[0].Emails) != 2 {
				t.Fatal("failed email did not retain the remaining fanout")
			}
			now = start
			if err := out.deliver(out.durable.state.Jobs[0]); !errors.Is(err, errMaintenanceDeliveryDeferred) {
				t.Fatalf("email final gate: %v", err)
			}
			if err := out.Emit(durableSample(101, 0)); err != nil {
				t.Fatal(err)
			}
			unknown := durableSample(102, 0)
			delete(unknown.Data[0], "loss")
			if err := out.Emit(unknown); err != nil {
				t.Fatal(err)
			}
			out.retryDelivery(context.Background())
			if err := out.Close(); err != nil {
				t.Fatal(err)
			}
			out = open()
			if !local {
				if err := out.Emit(unknown); err != nil {
					t.Fatal(err)
				}
			}
			now = end
			if err := out.reconcileMaintenanceAt(); err != nil {
				t.Fatal(err)
			}
			if len(out.durable.state.Jobs) != 2 {
				t.Fatal("unknown recovery generated a clear or replay duplicated a transition")
			}
			out.retryDelivery(context.Background())
			if event := <-events; event.State != "raised" {
				t.Fatalf("unexpected webhook: %+v", event)
			}
			if err := out.Emit(durableSample(103, 0)); err != nil {
				t.Fatal(err)
			}
			if len(out.durable.state.Jobs) != 3 || out.durable.state.Maintenance.Queued {
				t.Fatal("known recovery did not enqueue a complete clear")
			}
			out.retryDelivery(context.Background())
			if event := <-events; event.State != "cleared" {
				t.Fatalf("unexpected webhook: %+v", event)
			}
			calls, err := os.ReadFile(log)
			if err != nil || string(calls) != "command:1\nemail\nemail\ncommand:0\nemail\n" {
				t.Fatalf("incorrect ordered attempts: %q, %v", calls, err)
			}
			body, err := os.ReadFile(mail)
			if err != nil || strings.Count(string(body), "Subject: [SmokeAlert] loss was raised") != 2 ||
				strings.Count(string(body), "Subject: [SmokeAlert] loss was cleared") != 1 ||
				!strings.Contains(string(body), "To: ops@example.test,other@example.test") {
				t.Fatalf("incorrect email payload: %v %q", err, body)
			}
		})
	}
}

func TestMaintenanceReadsLegacyWebhookJobsAndMixedGenerations(t *testing.T) {
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(time.Hour), now.Add(2*time.Hour), "https://one.example.test/hook")
	cfg.Webhooks = append(cfg.Webhooks, AlertWebhookConfig{URL: "https://two.example.test/hook"})
	out := openTestAlert(t, cfg)
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	state := out.durable.state
	state.Jobs = append([]alertJob(nil), state.Jobs...)
	for i := range state.Jobs {
		state.Jobs[i].Maintenance = nil
	}
	if err := out.saveState(state); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	out = openTestAlert(t, cfg)
	if err := out.Emit(durableSample(101, 0)); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 4 || out.durable.state.Jobs[0].Maintenance != nil ||
		out.durable.state.Jobs[2].Maintenance == nil {
		t.Fatal("legacy and new transitions were not retained")
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	out = openTestAlert(t, cfg)
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Recipients = []AlertRecipient{{Command: "/bin/true"}}
	if _, err := NewAlertOutput(context.Background(), cfg); err == nil {
		t.Fatal("changed recipient configuration bypassed the fingerprint")
	}
}

func TestMaintenanceMixedFanoutCapacityIsAtomic(t *testing.T) {
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(time.Hour), now.Add(2*time.Hour), "https://example.test/hook")
	cfg.Recipients = []AlertRecipient{{Command: "/bin/true"}, {Email: "ops@example.test"}}
	cfg.From, cfg.Sendmail = "alerts@example.test", "/bin/true"
	out := openTestAlert(t, cfg)
	defer out.Close()
	for _, tc := range []struct {
		existing int
		wantErr  bool
	}{{1021, false}, {1022, true}} {
		state := out.durable.state
		state.Last = 1
		state.Maintenance = &maintenanceAlertState{Known: true, Active: true}
		state.Jobs = make([]alertJob, tc.existing)
		err := out.reconcileMaintenance(&state, now)
		if (err != nil) != tc.wantErr || state.Maintenance.Queued == tc.wantErr ||
			len(state.Jobs) != tc.existing+3*boolInt(!tc.wantErr) {
			t.Fatalf("fanout capacity=%d: jobs=%d queued=%v err=%v", tc.existing, len(state.Jobs), state.Maintenance.Queued, err)
		}
	}
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
