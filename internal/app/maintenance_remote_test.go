package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func remoteMaintenanceFixture(t *testing.T) Config {
	t.Helper()
	cfg := maintenanceTestConfig()
	cfg.SmokeRRD = map[string]rrd.SmokeConfig{"rrd_" + smokeSourceID("site/a"): {Step: 300}}
	pattern, err := smokeping.CompilePattern("loss", ">0%")
	if err != nil {
		t.Fatal(err)
	}
	cfg.SmokeRemoteAlerts = map[string]smokeping.AlertOutputConfig{
		smokeSourceID("site/a"): {
			Target:   smokeping.Target{Path: "site/a", Host: "192.0.2.1", Alerts: []string{"loss"}},
			Alerts:   map[string]smokeping.Alert{"loss": {Name: "loss", Type: "loss", Pattern: pattern, EdgeTrigger: true}},
			Webhooks: []smokeping.AlertWebhookConfig{{URL: "https://example.test/hook"}},
		},
	}
	return cfg
}

func TestRemoteMaintenanceValidationAndStatus(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "maintenance.json")
	base := maintenancePauseDocument("suppress-notifications", `["site/a"]`, `["agent1"]`)
	if err := os.WriteFile(path, []byte(base), 0600); err != nil {
		t.Fatal(err)
	}

	cfg := remoteMaintenanceFixture(t)
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	plan, err := LoadLocalMaintenancePauseFromEnvironment(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if plan.remoteAlertPlan("agent1", "site/a") == nil || plan.remoteAlertPlan("agent2", "site/a") != nil {
		t.Fatal("remote alert scope leaked")
	}
	status := plan.StatusAt(time.Date(2030, 1, 2, 10, 30, 0, 0, time.UTC))
	if !status.Remote || len(status.Targets) != 1 || !status.Targets[0].Active ||
		!status.Targets[0].Suppression || status.Targets[0].Sender != "agent1" {
		t.Fatalf("incorrect remote status: %+v", status)
	}
	recorder := httptest.NewRecorder()
	WithMaintenanceStatus(nil, nil, plan).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/maintenance", nil))
	if !strings.Contains(recorder.Body.String(), "only the selected target") ||
		!strings.Contains(recorder.Body.String(), "does not confirm sender participation") ||
		!strings.Contains(recorder.Body.String(), "a stale observation cannot reconcile a clear") ||
		strings.Contains(recorder.Body.String(), "Measurement pause scheduled") {
		t.Fatalf("misleading remote status: %s", recorder.Body)
	}
	for _, tc := range []struct {
		name string
		doc  string
		edit func(*Config)
	}{
		{"wildcard sender", maintenancePauseDocument("suppress-notifications", `["site/a"]`, `[]`), nil},
		{"wrong assignment", maintenancePauseDocument("suppress-notifications", `["site/a"]`, `["agent2"]`), nil},
		{"measurement pause", maintenancePauseDocument("pause-measurements", `["site/a"]`, `["agent1"]`), nil},
		{"certificate watch", base, func(c *Config) { c.SmokeCertificateWatches = []smokeping.CertificateWatchTarget{{Path: "site/b"}} }},
		{"sender silence", base, func(c *Config) { c.SmokeSenderSilenceAlert = &smokeping.SenderFreshnessAlertConfig{} }},
		{"local alert", base, func(c *Config) {
			c.SmokeAlerts = map[string]smokeping.AlertOutputConfig{"local": c.SmokeRemoteAlerts[smokeSourceID("site/a")]}
		}},
		{"missing remote alert", base, func(c *Config) { c.SmokeRemoteAlerts = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.doc), 0600); err != nil {
				t.Fatal(err)
			}
			cfg := remoteMaintenanceFixture(t)
			if tc.edit != nil {
				tc.edit(&cfg)
			}
			if _, err := LoadLocalMaintenancePauseFromEnvironment(cfg); err == nil {
				t.Fatal("accepted unsupported remote suppression")
			}
		})
	}
}

func TestRemoteMaintenanceExplicitSenderGroup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "maintenance.json")
	doc := maintenancePauseDocument("suppress-notifications", `["site/a"]`, `["agent1","agent2"]`)
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	cfg := remoteMaintenanceFixture(t)
	alertCfg := cfg.SmokeRemoteAlerts[smokeSourceID("site/a")]
	detector := alertCfg.Alerts["loss"]
	detector.Type = "rtt"
	var err error
	detector.Pattern, err = smokeping.CompilePattern("rtt", ">10,*2*,>10")
	if err != nil {
		t.Fatal(err)
	}
	alertCfg.Alerts["loss"] = detector
	cfg.SmokeRemoteAlerts[smokeSourceID("site/a")] = alertCfg
	if _, err := LoadLocalMaintenancePauseFromEnvironment(cfg); err == nil {
		t.Fatal("accepted a sender not assigned to the target")
	}
	cfg.SmokeTargetSlaves[smokeSourceID("site/a")] = []string{"agent1", "agent2"}
	plan, err := LoadLocalMaintenancePauseFromEnvironment(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, sender := range []string{"agent1", "agent2"} {
		if plan.remoteAlertPlan(sender, "site/a") == nil {
			t.Fatalf("sender %q not selected", sender)
		}
	}
	if plan.remoteAlertPlan("unassigned", "site/a") != nil || len(plan.StatusAt(time.Date(2030, 1, 2, 10, 30, 0, 0, time.UTC)).Targets) != 2 {
		t.Fatal("sender group leaked scope or omitted a status row")
	}
}
