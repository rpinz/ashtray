package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/web"
)

type incidentRuntimeSession struct {
	cancel  context.CancelFunc
	done    chan error
	url     string
	stopped bool
}

func startIncidentRuntime(t *testing.T, cfg Config) *incidentRuntimeSession {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &incidentRuntimeSession{cancel: cancel, done: make(chan error, 1), url: "http://" + listener.Addr().String()}
	ready := make(chan struct{})
	go func() { s.done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
	t.Cleanup(func() { s.stop(t) })
	select {
	case <-ready:
	case err := <-s.done:
		s.stopped = true
		t.Fatalf("runtime startup: %v", err)
	case <-time.After(4 * time.Second):
		t.Fatal("runtime did not start")
	}
	return s
}

func (s *incidentRuntimeSession) stop(t *testing.T) {
	t.Helper()
	if s.stopped {
		return
	}
	s.cancel()
	select {
	case err := <-s.done:
		s.stopped = true
		if err != nil {
			t.Errorf("runtime stop: %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Error("runtime did not stop")
	}
}

func waitIncident(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out waiting for incident condition")
}

func incidentHistoryRequest(t *testing.T, url string, authenticated bool) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url+"/incident-traces", nil)
	if err != nil {
		t.Fatal(err)
	}
	if authenticated {
		req.SetBasicAuth("viewer", "secret")
	}
	client := &http.Client{Timeout: time.Second}
	response, err := client.Do(req)
	if err != nil {
		return 0, ""
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return response.StatusCode, string(body)
}

func TestIncidentRuntimeEdgesAuthCooldownAndRestart(t *testing.T) {
	dir := t.TempDir()
	ping, trace := filepath.Join(dir, "ping"), filepath.Join(dir, "trace")
	bad, pingCalls, traceCalls := filepath.Join(dir, "bad"), filepath.Join(dir, "pings"), filepath.Join(dir, "traces")
	hang, started, alerts := filepath.Join(dir, "hang"), filepath.Join(dir, "started"), filepath.Join(dir, "alerts")
	pingScript := fmt.Sprintf("#!/bin/sh\necho ping >> %q\nif [ -f %q ]; then echo '192.0.2.1 : -'; else echo '192.0.2.1 : 1.0'; fi\n", pingCalls, bad)
	traceScript := fmt.Sprintf("#!/bin/sh\necho trace >> %q\nif [ -f %q ]; then echo \"$$\" > %q; exec sleep 30; fi\nprintf '1 192.0.2.9 1 ms\\n'\n", traceCalls, hang, started)
	notify := filepath.Join(dir, "notify")
	notifyScript := fmt.Sprintf("#!/bin/sh\necho \"$6\" >> %q\n", alerts)
	for path, script := range map[string]string{ping: pingScript, trace: traceScript, notify: notifyScript} {
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	pattern, err := smokeping.CompilePattern("loss", ">0%")
	if err != nil {
		t.Fatal(err)
	}
	cfg := incidentTestConfig(map[string]string{"router": "192.0.2.1"})
	source := smokeSourceID("router")
	cfg.Probes = []fping.Probe{{Name: source, Command: ping, Hosts: []string{"192.0.2.1"},
		Count: 1, Period: 20, Interval: 100 * time.Millisecond, SmokeMode: true, SmokeMedian: true,
		SmokeOptions: fping.SmokeOptions{UseStdout: true}}}
	cfg.SmokeAlerts = map[string]smokeping.AlertOutputConfig{"alerts": {
		Target:     smokeping.Target{Path: "router", Host: "192.0.2.1", Alerts: []string{"loss"}},
		Alerts:     map[string]smokeping.Alert{"loss": {Type: "loss", Pattern: pattern, EdgeTrigger: true}},
		Recipients: []smokeping.AlertRecipient{{Command: notify}},
	}}
	cfg.ProbeOutputs = map[string][]string{source: {"alerts", "vodka"}}
	cfg.RuntimeDir, cfg.DashboardOutput, cfg.Limit = dir, "vodka", 5
	cfg.DashboardAuthFile = filepath.Join(dir, "auth")
	if err := os.WriteFile(cfg.DashboardAuthFile, []byte("viewer:secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfg.DashboardAuthFile, 0600); err != nil {
		t.Fatal(err)
	}
	configPath := incidentTestWrite(t, incidentTestMarshal(t, incidentTestJSON(trace, "router")))
	t.Setenv("ASHTRAY_INCIDENT_TRACE_CONFIG", configPath)
	t.Setenv("ASHTRAY_INCIDENT_TRACE_VANTAGE", "edge1")
	session := startIncidentRuntime(t, cfg)
	waitIncident(t, func() bool {
		data, _ := os.ReadFile(pingCalls)
		return strings.Count(string(data), "ping") >= 2
	})
	if _, err := os.Stat(traceCalls); !os.IsNotExist(err) {
		t.Fatal("startup healthy samples caused traffic")
	}
	if code, body := incidentHistoryRequest(t, session.url, false); code != http.StatusUnauthorized || strings.Contains(body, "router") {
		t.Fatalf("unauthorized: %d %s", code, body)
	}
	if err := os.WriteFile(bad, nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitIncident(t, func() bool {
		code, body := incidentHistoryRequest(t, session.url, true)
		return code == http.StatusOK && strings.Contains(body, "router — incident") && strings.Contains(body, "192.0.2.9")
	})
	_, body := incidentHistoryRequest(t, session.url, true)
	if !strings.Contains(body, "Local vantage: edge1") || strings.Contains(body, "Comparison with previous healthy capture") {
		t.Fatalf("initial incident fabricated baseline: %s", body)
	}
	waitIncident(t, func() bool {
		data, _ := os.ReadFile(alerts)
		return strings.Contains(string(data), "1\n")
	})
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
	waitIncident(t, func() bool {
		data, _ := os.ReadFile(alerts)
		return strings.Contains(string(data), "0\n")
	})
	data, _ := os.ReadFile(traceCalls)
	if strings.Count(string(data), "trace") != 1 {
		t.Fatalf("cooldown did not drop clear: %q", data)
	}
	session.stop(t)
	session = startIncidentRuntime(t, cfg)
	code, body := incidentHistoryRequest(t, session.url, true)
	if code != http.StatusOK || !strings.Contains(body, "No captures.") {
		t.Fatalf("restart retained private history: %d %s", code, body)
	}
	if err := os.WriteFile(hang, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitIncident(t, func() bool {
		_, err := os.Stat(started)
		return err == nil
	})
	pidData, err := os.ReadFile(started)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(pidData)))
	if err != nil {
		t.Fatal(err)
	}
	session.stop(t)
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("owned traceroute process was not reaped: pid=%d err=%v", pid, err)
	}
}

func TestIncidentRuntimeRejectsUnauthenticatedAndMissingDetectors(t *testing.T) {
	cfg := incidentTestConfig(map[string]string{"router": "192.0.2.1"})
	path := incidentTestWrite(t, incidentTestMarshal(t, incidentTestJSON("/bin/true", "router")))
	t.Setenv("ASHTRAY_INCIDENT_TRACE_CONFIG", path)
	t.Setenv("ASHTRAY_INCIDENT_TRACE_VANTAGE", "edge1")
	if _, err := newIncidentDiagnostics(cfg, nil); err == nil {
		t.Fatal("accepted unauthenticated dashboard")
	}
	dir := t.TempDir()
	authFile := filepath.Join(dir, "auth")
	if err := os.WriteFile(authFile, []byte("viewer:secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(authFile, 0600); err != nil {
		t.Fatal(err)
	}
	cfg.DashboardOutput = "vodka"
	auth, err := web.LoadDashboardAuth(authFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newIncidentDiagnostics(cfg, auth); err == nil {
		t.Fatal("accepted target without routed local alert")
	}
	cfg.SmokeSlave = &smokeping.SlaveConfig{SlaveName: "edge1"}
	if _, err := newIncidentDiagnostics(cfg, auth); err == nil {
		t.Fatal("accepted remote sender runtime")
	}
	cfg.SmokeSlave = nil
	source := smokeSourceID("router")
	cfg.ProbeOutputs = map[string][]string{source: {"alerts"}, "other": {"alerts"}}
	cfg.SmokeAlerts = map[string]smokeping.AlertOutputConfig{"alerts": {
		Target: smokeping.Target{Path: "router", Host: "192.0.2.1", Alerts: []string{"loss"}},
	}}
	if _, err := newIncidentDiagnostics(cfg, auth); err == nil {
		t.Fatal("accepted shared alert output")
	}
}
