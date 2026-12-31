package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestLocalMaintenanceRuntimeUnknownRestartAndExpiry(t *testing.T) {
	dir := t.TempDir()
	address := filepath.Join(dir, "host.adr")
	flag := filepath.Join(dir, "fail")
	if err := os.WriteFile(address, []byte("127.0.0.1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(flag, nil, 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "fping")
	script := fmt.Sprintf("#!/bin/sh\nfor host do :; done\nif [ -f '%s' ]; then result=-; else result=1; fi\nprintf '%%s : %%s\\n' \"$host\" \"$result\" >&2\n", flag)
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	native := filepath.Join(dir, "native.conf")
	text := fmt.Sprintf(`*** General ***
datadir = %s
offset = 0%%
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 10
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ site
host = 127.0.0.1
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(native, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, native)
	if err != nil {
		t.Fatal(err)
	}
	source := smokeSourceID("site")
	cfg.SmokeRRD = nil
	cfg.SmokeSchedules = nil
	cfg.Probes[0].Interval = 100 * time.Millisecond
	cfg.Probes[0].DynamicAddressFile = address
	cfg.Probes[0].DynamicTargetHost = "127.0.0.1"
	calls := filepath.Join(dir, "notifications")
	command := filepath.Join(dir, "command")
	sendmail := filepath.Join(dir, "sendmail")
	if err := os.WriteFile(command, []byte(fmt.Sprintf("#!/bin/sh\nprintf 'command:%%s\\n' \"$6\" >> '%s'\n", calls)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sendmail, []byte(fmt.Sprintf("#!/bin/sh\ncat > /dev/null\nprintf 'email\\n' >> '%s'\n", calls)), 0700); err != nil {
		t.Fatal(err)
	}
	pattern, err := smokeping.CompilePattern("loss", ">0%")
	if err != nil {
		t.Fatal(err)
	}
	cfg.SmokeAlerts = map[string]smokeping.AlertOutputConfig{"alerts": {
		Target:     smokeping.Target{Path: "site", Host: "127.0.0.1", Alerts: []string{"loss"}, Recipients: []smokeping.AlertRecipient{{Email: "ops@example.test"}}},
		Alerts:     map[string]smokeping.Alert{"loss": {Name: "loss", Type: "loss", Pattern: pattern, EdgeTrigger: true}},
		Recipients: []smokeping.AlertRecipient{{Command: command}},
		From:       "alerts@example.test", Sendmail: sendmail,
		Webhooks: []smokeping.AlertWebhookConfig{{URL: "https://127.0.0.1:1/one"}, {URL: "https://127.0.0.1:1/two"}},
	}}
	cfg.ProbeOutputs[source] = []string{"vodka", "alerts"}
	now := time.Now().UTC()
	start, end := now.Add(1500*time.Millisecond), now.Add(4*time.Second)
	schedule := fmt.Sprintf(`{"enabled":true,"windows":[{"id":"w","start":%q,"end":%q,"targets":["site"],"action":"suppress-notifications"}]}`,
		start.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano))
	path := filepath.Join(dir, "maintenance.json")
	if err := os.WriteFile(path, []byte(schedule), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	t.Setenv("ASHTRAY_LOCAL_MAINTENANCE_BASELINE", "cleared")
	startRuntime := func() func() {
		t.Helper()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done, ready := make(chan error, 1), make(chan struct{})
		go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
		select {
		case <-ready:
		case err := <-done:
			cancel()
			t.Fatalf("local runtime startup: %v", err)
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("local runtime startup timeout")
		}
		return func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("local runtime stopped: %v", err)
			}
		}
	}
	type savedState struct {
		Last int64
		Jobs []struct {
			Webhook struct {
				Index int
				Event struct {
					State    string
					Sequence int64
				}
			}
		}
		Maintenance struct{ Known, Active, Queued bool }
	}
	statePath := smokeping.LocalMaintenanceAlertStateFile(dir, "site")
	await := func(deadline time.Time, check func(savedState) bool) savedState {
		t.Helper()
		var state savedState
		for time.Now().Before(deadline) {
			data, err := os.ReadFile(statePath)
			if err == nil && json.Unmarshal(data, &state) == nil && check(state) {
				return state
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("local checkpoint condition timed out: %+v", state)
		return state
	}
	stop := startRuntime()
	defer func() { stop() }()
	initial := await(start, func(s savedState) bool { return s.Maintenance.Active && s.Maintenance.Queued && len(s.Jobs) == 2 })
	if initial.Jobs[0].Webhook.Event.State != "raised" || initial.Jobs[0].Webhook.Event.Sequence == 0 {
		t.Fatalf("missing durable initial raise: %+v", initial)
	}
	received, err := os.ReadFile(calls)
	if err != nil || string(received) != "command:1\nemail\n" {
		t.Fatalf("initial recipient deliveries: %q, %v", received, err)
	}
	time.Sleep(time.Until(start.Add(100 * time.Millisecond)))
	if err := os.Remove(flag); err != nil {
		t.Fatal(err)
	}
	suppressed := await(end.Add(-time.Second), func(s savedState) bool {
		return s.Maintenance.Known && !s.Maintenance.Active && s.Last > initial.Last
	})
	if len(suppressed.Jobs) != 2 || !suppressed.Maintenance.Queued {
		t.Fatalf("recovery escaped the suppression window: %+v", suppressed)
	}
	if err := os.Remove(address); err != nil {
		t.Fatal(err)
	}
	unknown := await(end.Add(-time.Second), func(s savedState) bool { return !s.Maintenance.Known && s.Last > suppressed.Last })
	if len(unknown.Jobs) != 2 || !unknown.Maintenance.Queued {
		t.Fatalf("unknown result changed the queued incident: %+v", unknown)
	}
	stop()
	stop = func() {}
	t.Setenv("ASHTRAY_LOCAL_MAINTENANCE_BASELINE", "")
	stop = startRuntime()
	await(end.Add(-200*time.Millisecond), func(s savedState) bool { return s.Last > unknown.Last && !s.Maintenance.Known })
	time.Sleep(time.Until(end.Add(200 * time.Millisecond)))
	after := await(end.Add(time.Second), func(s savedState) bool { return !s.Maintenance.Known })
	if len(after.Jobs) != 2 || !after.Maintenance.Queued {
		t.Fatalf("unknown at expiry produced a clear: %+v", after)
	}
	received, err = os.ReadFile(calls)
	if err != nil || string(received) != "command:1\nemail\n" {
		t.Fatalf("suppression sent or regenerated recipients: %q, %v", received, err)
	}
	if err := os.WriteFile(address, []byte("127.0.0.1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cleared := await(time.Now().Add(3*time.Second), func(s savedState) bool { return s.Maintenance.Known && !s.Maintenance.Queued && len(s.Jobs) == 6 })
	if cleared.Jobs[4].Webhook.Event.State != "cleared" || cleared.Jobs[5].Webhook.Event.State != "cleared" {
		t.Fatalf("recovery fanout was not ordered: %+v", cleared.Jobs)
	}
}
