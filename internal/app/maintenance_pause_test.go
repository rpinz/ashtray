package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/message"
	probeutil "github.com/rpinz/ashtray/internal/probe"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func maintenancePauseFixture() Config {
	cfg := maintenanceTestConfig()
	cfg.SmokeMaster = nil
	cfg.Probes = []fping.Probe{{Name: smokeSourceID("site/a")}, {Name: smokeSourceID("site/b")}}
	cfg.ProbeOutputs = map[string][]string{smokeSourceID("site/a"): {"vodka"}, smokeSourceID("site/b"): {"vodka"}}
	return cfg
}

func maintenancePauseDocument(action, targets, senders string) string {
	return fmt.Sprintf(`{"enabled":true,"windows":[{"id":"window","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z","action":%q,"targets":%s,"senders":%s}]}`, action, targets, senders)
}

func TestLocalMaintenancePauseOwnershipValidation(t *testing.T) {
	tests := []struct {
		name    string
		cfg     func() Config
		sender  string
		action  string
		targets string
		senders string
		wantErr string
	}{
		{"local standalone", maintenancePauseFixture, "", "pause-measurements", `["site/a"]`, `[]`, ""},
		{"receiver refuses remote sender", maintenancePauseFixture, "", "pause-measurements", `["site/a"]`, `["agent1"]`, "only the local sender"},
		{"notification suppression refused", maintenancePauseFixture, "", "suppress-notifications", `["site/a"]`, `[]`, "only pause-measurements"},
		{"wildcard target refused", maintenancePauseFixture, "", "pause-measurements", `[]`, `[]`, "explicit local targets"},
		{"unknown target", maintenancePauseFixture, "", "pause-measurements", `["missing"]`, `[]`, "unknown target"},
		{"remote only target", func() Config { c := maintenancePauseFixture(); c.Probes = c.Probes[1:]; return c }, "", "pause-measurements", `["site/a"]`, `[]`, "locally executing probe"},
		{"receiver rejected", func() Config {
			c := maintenancePauseFixture()
			c.SmokeMaster = &SmokeMasterConfig{Senders: []SmokeMasterSender{{Name: "agent1"}}}
			return c
		}, "", "pause-measurements", `["site/a"]`, `[]`, "receiver"},
		{"duplicate runner", func() Config { c := maintenancePauseFixture(); c.Probes = append(c.Probes, c.Probes[0]); return c }, "", "pause-measurements", `["site/a"]`, `[]`, "exactly one"},
		{"independent certificate watch", func() Config {
			c := maintenancePauseFixture()
			c.SmokeCertificateWatches = []smokeping.CertificateWatchTarget{{Path: "site/a"}}
			return c
		}, "", "pause-measurements", `["site/a"]`, `[]`, "certificate watch"},
		{"untrusted sender", maintenancePauseFixture, "agent1", "pause-measurements", `["site/a"]`, `["agent1"]`, "requires configured local sender"},
		{"sender mismatch", func() Config {
			c := maintenancePauseFixture()
			c.SmokeSlave = &smokeping.SlaveConfig{SlaveName: "agent1"}
			return c
		}, "agent2", "pause-measurements", `["site/a"]`, `["agent2"]`, "does not match"},
		{"sender wildcard refused", func() Config {
			c := maintenancePauseFixture()
			c.SmokeSlave = &smokeping.SlaveConfig{SlaveName: "agent1"}
			return c
		}, "agent1", "pause-measurements", `["site/a"]`, `[]`, "only the local sender"},
		{"sender requires receiver gap reconciliation", func() Config {
			c := maintenancePauseFixture()
			c.SmokeSlave = &smokeping.SlaveConfig{SlaveName: "agent1", Targets: c.SmokeTargets}
			return c
		}, "agent1", "pause-measurements", `["site/a"]`, `["agent1"]`, "receiver-side gap reconciliation"},
		{"sender missing assignment", func() Config {
			c := maintenancePauseFixture()
			c.SmokeSlave = &smokeping.SlaveConfig{SlaveName: "agent1"}
			return c
		}, "agent1", "pause-measurements", `["site/a"]`, `["agent1"]`, "not owned"},
		{"network preflight", func() Config {
			c := maintenancePauseFixture()
			c.Probes = c.Probes[1:]
			c.SmokeSSHProbes = []smokeping.SSHProbe{{Name: smokeSourceID("site/a"), InitHost: "example.test"}}
			return c
		}, "", "pause-measurements", `["site/a"]`, `[]`, "SSH initialization"},
		{"TCPPing calibration", func() Config {
			c := maintenancePauseFixture()
			c.Probes = c.Probes[1:]
			c.SmokeTCPProbes = []smokeping.TCPPingProbe{{Name: smokeSourceID("site/a")}}
			return c
		}, "", "pause-measurements", `["site/a"]`, `[]`, "TCPPing localhost calibration"},
		{"NFSping calibration", func() Config {
			c := maintenancePauseFixture()
			c.Probes = c.Probes[1:]
			c.SmokeNFSProbes = []smokeping.NFSpingProbe{{Name: smokeSourceID("site/a")}}
			return c
		}, "", "pause-measurements", `["site/a"]`, `[]`, "NFSping localhost calibration"},
		{"IRTT version subprocess", func() Config {
			c := maintenancePauseFixture()
			c.Probes = c.Probes[1:]
			c.SmokeIRTTProbes = []smokeping.IRTTProbe{{Name: smokeSourceID("site/a")}}
			return c
		}, "", "pause-measurements", `["site/a"]`, `[]`, "IRTT version subprocess"},
		{"local alert detector", func() Config {
			c := maintenancePauseFixture()
			c.ProbeOutputs = map[string][]string{smokeSourceID("site/a"): {"alerts_a"}}
			c.SmokeAlerts = map[string]smokeping.AlertOutputConfig{"alerts_a": {}}
			return c
		}, "", "pause-measurements", `["site/a"]`, `[]`, "unsupported local output"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := DecodeLocalMaintenancePause(strings.NewReader(maintenancePauseDocument(test.action, test.targets, test.senders)), test.cfg(), test.sender)
			if test.wantErr == "" && err != nil {
				t.Fatal(err)
			}
			if test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("got error %v, want %q", err, test.wantErr)
			}
		})
	}
}

func TestLocalMaintenancePauseRejectsUnsafeConfigFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "schedule.json")
	if err := os.WriteFile(path, []byte(maintenancePauseDocument("pause-measurements", `["site/a"]`, `[]`)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLocalMaintenancePause(path, maintenancePauseFixture(), ""); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLocalMaintenancePause(link, maintenancePauseFixture(), ""); err == nil {
		t.Fatal("accepted symlink")
	}
}

func TestLocalMaintenancePauseWindowAndTimedRunner(t *testing.T) {
	pause, err := DecodeLocalMaintenancePause(strings.NewReader(maintenancePauseDocument("pause-measurements", `["site/a"]`, `[]`)), maintenancePauseFixture(), "")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	source := smokeSourceID("site/a")
	for _, tc := range []struct {
		at   time.Time
		want bool
	}{
		{start.Add(-time.Nanosecond), false}, {start, true},
		{end.Add(-time.Nanosecond), true}, {end, false},
	} {
		if got := pause.DecisionAt(source, tc.at).PauseMeasurements; got != tc.want {
			t.Errorf("at %s: got pause %v", tc.at, got)
		}
	}
	if pause.DecisionAt(smokeSourceID("site/b"), start).PauseMeasurements {
		t.Fatal("unselected local target was paused")
	}
	var clockCalls, probeCalls, emits atomic.Int32
	pause.now = func() time.Time {
		if clockCalls.Add(1) == 1 {
			return start
		}
		return end
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ctx = pause.WithTimedGate(ctx, source)
	err = probeutil.RunTimed(ctx, 10*time.Millisecond, func(context.Context) (message.Message, error) {
		probeCalls.Add(1)
		return message.Message{}, nil
	}, func(message.Message) error {
		emits.Add(1)
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || clockCalls.Load() != 2 || probeCalls.Load() != 1 || emits.Load() != 1 {
		t.Fatalf("pause/resume: checks=%d probes=%d emits=%d err=%v", clockCalls.Load(), probeCalls.Load(), emits.Load(), err)
	}
}

func TestLocalMaintenancePauseForkAndSerialContext(t *testing.T) {
	pause, err := DecodeLocalMaintenancePause(strings.NewReader(maintenancePauseDocument("pause-measurements", `["site/a"]`, `[]`)), maintenancePauseFixture(), "")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	pause.now = func() time.Time { return start }
	ctx := pause.WithSerialForkGate(context.Background())
	var pausedCalls, otherCalls atomic.Int32
	targets := []forkTarget{
		{runner: probeRunner{name: smokeSourceID("site/a"), once: func(context.Context) (message.Message, error) { pausedCalls.Add(1); return message.Message{}, nil }}},
		{runner: probeRunner{name: smokeSourceID("site/b"), once: func(context.Context) (message.Message, error) { otherCalls.Add(1); return message.Message{}, nil }}},
	}
	results, err := runPerlForkBatches(ctx, targets, 2, time.Second)
	if err != nil || len(results) != 1 || pausedCalls.Load() != 0 || otherCalls.Load() != 1 {
		t.Fatalf("fork pause results=%v paused=%d other=%d err=%v", results, pausedCalls.Load(), otherCalls.Load(), err)
	}
	if skipped, err := checkMaintenanceProbeGate(ctx, smokeSourceID("site/a")); err != nil || !skipped {
		t.Fatalf("serial gate skipped=%v err=%v", skipped, err)
	}
}

func TestLocalMaintenancePauseRestartAndDisabled(t *testing.T) {
	cfg := maintenancePauseFixture()
	document := maintenancePauseDocument("pause-measurements", `["site/a"]`, `[]`)
	first, err := DecodeLocalMaintenancePause(strings.NewReader(document), cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := DecodeLocalMaintenancePause(strings.NewReader(document), cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2030, 1, 2, 10, 30, 0, 0, time.UTC)
	if !first.DecisionAt(smokeSourceID("site/a"), at).PauseMeasurements ||
		!restarted.DecisionAt(smokeSourceID("site/a"), at).PauseMeasurements {
		t.Fatal("restart changed the active maintenance decision")
	}
	disabled, err := DecodeLocalMaintenancePause(strings.NewReader(strings.Replace(document, `"enabled":true`, `"enabled":false`, 1)), cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	if disabled.DecisionAt(smokeSourceID("site/a"), at).PauseMeasurements {
		t.Fatal("disabled maintenance was active")
	}
	if _, err := DecodeLocalMaintenancePause(strings.NewReader(strings.Replace(document, `"enabled":true`, `"enabled":false`, 1)), cfg, "remote"); err == nil {
		t.Fatal("disabled configuration bypassed ownership validation")
	}
}
