package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/incidenttrace"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/web"
)

func TestIncidentRuntimeClearCreatesRealHealthyBaseline(t *testing.T) {
	dir := t.TempDir()
	trace := filepath.Join(dir, "trace")
	if err := os.WriteFile(trace, []byte("#!/bin/sh\nprintf '1 192.0.2.9 1 ms\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	pattern, err := smokeping.CompilePattern("loss", ">0%")
	if err != nil {
		t.Fatal(err)
	}
	cfg := incidentTestConfig(map[string]string{"router": "192.0.2.1"})
	source := smokeSourceID("router")
	cfg.DashboardOutput = "vodka"
	cfg.ProbeOutputs = map[string][]string{source: {"alerts"}}
	cfg.SmokeAlerts = map[string]smokeping.AlertOutputConfig{"alerts": {
		Target: smokeping.Target{Path: "router", Host: "192.0.2.1", Alerts: []string{"loss"}},
		Alerts: map[string]smokeping.Alert{"loss": {Type: "loss", Pattern: pattern, EdgeTrigger: true}},
	}}
	path := incidentTestWrite(t, incidentTestMarshal(t, incidentTestJSON(trace, "router")))
	t.Setenv("ASHTRAY_INCIDENT_TRACE_CONFIG", path)
	t.Setenv("ASHTRAY_INCIDENT_TRACE_VANTAGE", "edge1")
	diagnostics, err := newIncidentDiagnostics(cfg, &web.DashboardAuth{})
	if err != nil {
		t.Fatal(err)
	}
	diagnostics.manager.Close()
	fast := diagnostics.settings.Trace
	fast.Cooldown = time.Nanosecond
	diagnostics.manager, err = incidenttrace.New(fast)
	if err != nil {
		t.Fatal(err)
	}
	defer diagnostics.manager.Close()
	alertConfig := cfg.SmokeAlerts["alerts"]
	diagnostics.configureAlert("alerts", &alertConfig)
	alert, err := smokeping.NewAlertOutput(context.Background(), alertConfig)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { diagnostics.run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	emit := func(loss float64) {
		t.Helper()
		if err := alert.Emit(message.Message{Type: "fping", Data: []map[string]any{
			{"host": "192.0.2.1", "loss": loss, "median": 1.0},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	emit(0)
	if len(diagnostics.manager.History()) != 0 {
		t.Fatal("startup fabricated a healthy baseline")
	}
	emit(.5)
	waitIncident(t, func() bool { return len(diagnostics.manager.History()) == 1 })
	if h := diagnostics.manager.History(); h[0].Kind != incidenttrace.Incident || len(h[0].Comparison) != 0 {
		t.Fatalf("first incident: %+v", h)
	}
	emit(0)
	waitIncident(t, func() bool { return len(diagnostics.manager.History()) == 2 })
	if h := diagnostics.manager.History(); h[1].Kind != incidenttrace.Healthy || h[1].Error != "" {
		t.Fatalf("clear: %+v", h)
	}
	emit(.5)
	waitIncident(t, func() bool { return len(diagnostics.manager.History()) == 3 })
	history := diagnostics.manager.History()
	if got := history[2]; got.Error != "" || len(got.Comparison) != 1 || got.Comparison[0].Status != "same" {
		t.Fatalf("previous healthy path not compared: %+v", got)
	}
}
