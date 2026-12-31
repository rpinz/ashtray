package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func localSuppressionFixture(t *testing.T) (Config, string) {
	t.Helper()
	cfg := maintenancePauseFixture()
	cfg.RuntimeDir = t.TempDir()
	cfg.DashboardOutput = "vodka"
	source := smokeSourceID("site/a")
	cfg.SmokeAlerts = map[string]smokeping.AlertOutputConfig{"alerts": remoteMaintenanceFixture(t).SmokeRemoteAlerts[source]}
	cfg.ProbeOutputs[source] = []string{"vodka", "alerts"}
	path := filepath.Join(cfg.RuntimeDir, "maintenance.json")
	if err := os.WriteFile(path, []byte(maintenancePauseDocument("suppress-notifications", `["site/a"]`, `[]`)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	t.Setenv("ASHTRAY_LOCAL_MAINTENANCE_BASELINE", "cleared")
	return cfg, path
}

func TestLocalSuppressionValidationAndMigration(t *testing.T) {
	cfg, path := localSuppressionFixture(t)
	plan, err := LoadLocalMaintenancePauseFromEnvironment(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if plan.localAlerts["alerts"] != "site/a" {
		t.Fatal("local alert not selected")
	}
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		at     time.Time
		active bool
	}{{start.Add(-time.Nanosecond), false}, {start, true}, {start.Add(time.Hour), false}} {
		status := plan.StatusAt(tc.at)
		if !status.Suppression || len(status.Targets) != 1 || !status.Targets[0].Suppression || status.Targets[0].Active != tc.active {
			t.Fatalf("local status at %v: %+v", tc.at, status)
		}
	}
	t.Setenv("ASHTRAY_LOCAL_MAINTENANCE_BASELINE", "")
	if _, err := LoadLocalMaintenancePauseFromEnvironment(cfg); err == nil || !strings.Contains(err.Error(), "BASELINE") {
		t.Fatalf("missing initial baseline accepted: %v", err)
	}
	state := smokeping.LocalMaintenanceAlertStateFile(cfg.RuntimeDir, "site/a")
	if err := os.MkdirAll(filepath.Dir(state), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLocalMaintenancePauseFromEnvironment(cfg); err != nil {
		t.Fatalf("existing checkpoint needs no new baseline: %v", err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", "")
	if err := os.Unsetenv("ASHTRAY_MAINTENANCE_FILE"); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLocalMaintenancePauseFromEnvironment(cfg); err == nil || !strings.Contains(err.Error(), "original schedule") {
		t.Fatalf("disabled local checkpoint accepted: %v", err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	cfg.SmokeAlerts = nil
	if _, err := LoadLocalMaintenancePauseFromEnvironment(cfg); err == nil {
		t.Fatal("removed alert accepted with existing checkpoint")
	}
}

func TestLocalSuppressionRejectsMixedActions(t *testing.T) {
	cfg, path := localSuppressionFixture(t)
	mixed := `{"enabled":true,"windows":[{"id":"s","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z","targets":["site/a"],"action":"suppress-notifications"},{"id":"p","start":"2030-01-02T12:00:00Z","end":"2030-01-02T13:00:00Z","targets":["site/b"],"action":"pause-measurements"}]}`
	if err := os.WriteFile(path, []byte(mixed), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLocalMaintenancePauseFromEnvironment(cfg); err == nil || !strings.Contains(err.Error(), "cannot be mixed") {
		t.Fatalf("accepted mixed local actions: %v", err)
	}
}

func TestLocalSuppressionAcceptsNumericRTTGap(t *testing.T) {
	cfg, _ := localSuppressionFixture(t)
	alert := cfg.SmokeAlerts["alerts"]
	detector := alert.Alerts["loss"]
	detector.Type = "rtt"
	var err error
	detector.Pattern, err = smokeping.CompilePattern("rtt", ">10,*2*,>10")
	if err != nil {
		t.Fatal(err)
	}
	alert.Alerts["loss"] = detector
	cfg.SmokeAlerts["alerts"] = alert
	if _, err := LoadLocalMaintenancePauseFromEnvironment(cfg); err != nil {
		t.Fatal(err)
	}
}

func TestLocalSuppressionRejectsUnsupportedModes(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Config)
	}{
		{"recipient", func(c *Config) {
			a := c.SmokeAlerts["alerts"]
			a.Recipients = []smokeping.AlertRecipient{{Email: "not-an-email"}}
			c.SmokeAlerts["alerts"] = a
		}},
		{"non-edge", func(c *Config) {
			a := c.SmokeAlerts["alerts"]
			d := a.Alerts["loss"]
			d.EdgeTrigger = false
			a.Alerts["loss"] = d
		}},
		{"certificate", func(c *Config) { c.SmokeCertificateWatches = []smokeping.CertificateWatchTarget{{Path: "elsewhere"}} }},
		{"remote alert identity", func(c *Config) {
			a := c.SmokeAlerts["alerts"]
			a.Sender = "agent"
			c.SmokeAlerts["alerts"] = a
		}},
		{"extra output", func(c *Config) {
			c.ProbeOutputs[smokeSourceID("site/a")] = append(c.ProbeOutputs[smokeSourceID("site/a")], "unknown")
		}},
		{"shared alert", func(c *Config) {
			c.ProbeOutputs[smokeSourceID("site/b")] = append(c.ProbeOutputs[smokeSourceID("site/b")], "alerts")
		}},
		{"ambiguous alert route", func(c *Config) {
			c.Prometheus = map[string]int{"alerts": 1234}
		}},
		{"missing dashboard", func(c *Config) {
			c.DashboardOutput = ""
		}},
		{"distributed", func(c *Config) { c.SmokeSlave = &smokeping.SlaveConfig{SlaveName: "agent1"} }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := localSuppressionFixture(t)
			tc.edit(&cfg)
			if _, err := LoadLocalMaintenancePauseFromEnvironment(cfg); err == nil {
				t.Fatal("accepted unsupported local suppression configuration")
			}
		})
	}
}
