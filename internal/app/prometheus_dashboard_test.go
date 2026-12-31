package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	promoutput "github.com/rpinz/ashtray/internal/prometheus"
)

func TestDashboardMetricsStatusTransitions(t *testing.T) {
	cfg := maintenancePauseFixture()
	now := time.Now().UTC()
	schedule := fmt.Sprintf(`{"enabled":true,"windows":[{"id":"upgrade","start":%q,"end":%q,"targets":["site/a"],"action":"pause-measurements"}]}`,
		now.Add(-time.Minute).Format(time.RFC3339), now.Add(time.Minute).Format(time.RFC3339))
	pause, err := DecodeLocalMaintenancePause(strings.NewReader(schedule), cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	tracker := newReadinessTracker()
	tracker.configure(map[string][]string{"probe": {"rrd"}}, map[string]componentReadiness{"edge:site/a": {State: "unknown"}}, map[string]string{"sender": "unknown"})
	tracker.setStatus("ready")
	output := promoutput.New()
	if err := output.RegisterCollector(newDashboardStatusCollector(tracker, pause)); err != nil {
		t.Fatal(err)
	}
	scrape := func(want ...string) {
		t.Helper()
		w := httptest.NewRecorder()
		output.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("scrape: %d %s", w.Code, w.Body)
		}
		for _, line := range want {
			if !strings.Contains(w.Body.String(), line) {
				t.Errorf("missing %q in %s", line, w.Body)
			}
		}
	}
	scrape(`ashtray_runtime_status{state="unknown"} 1`,
		`ashtray_output_status{output="rrd",source="probe",state="unknown"} 1`,
		`ashtray_receiver_persistence_status{assignment="edge:site/a",state="unknown"} 1`,
		`ashtray_delivery_status{output="sender",state="unknown"} 1`,
		`ashtray_maintenance_scheduled{action="pause-measurements",sender="",target="site/a"} 1`)
	tracker.observeOutput("probe", "rrd", fmt.Errorf("private detail"))
	scrape(`ashtray_runtime_status{state="degraded"} 1`, `ashtray_output_status{output="rrd",source="probe",state="error"} 1`)
	tracker.observeOutput("probe", "rrd", nil)
	tracker.observeCheck("edge:site/a", nil)
	scrape(`ashtray_runtime_status{state="ready"} 1`, `ashtray_output_status{output="rrd",source="probe",state="ok"} 1`)
}

func TestNativeDashboardMetricsListener(t *testing.T) {
	if _, err := exec.LookPath("rrdtool"); err != nil {
		t.Skip("rrdtool is required")
	}
	dir := t.TempDir()
	ping, config, auth := filepath.Join(dir, "fping"), filepath.Join(dir, "smokeping.conf"), filepath.Join(dir, "auth")
	for path, content := range map[string]string{
		ping: "#!/bin/sh\nprintf 'localhost : 1 3\\n' >&2\n",
		auth: "scraper:password\n",
		config: fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 2
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ site
++ router
host = localhost
`, filepath.Join(dir, "data"), ping),
	} {
		mode := os.FileMode(0600)
		if path == ping {
			mode = 0700
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := LoadSmokePingConfigFiltered(dir, config, nil)
	if err != nil {
		t.Fatal(err)
	}
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg.MetricsListen = reservation.Addr().String()
	legacy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	legacyAddress := legacy.Addr().String()
	cfg.Prometheus = map[string]int{"legacy": legacy.Addr().(*net.TCPAddr).Port}
	reservation.Close()
	legacy.Close()
	cfg.MetricsAuthFile = auth
	dashboard, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, dashboard, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	url := "http://" + cfg.MetricsListen + "/metrics"
	deadline := time.Now().Add(10 * time.Second)
	for {
		response, err := client.Get(url)
		if err == nil {
			response.Body.Close()
			if response.StatusCode != http.StatusUnauthorized {
				t.Fatalf("metrics without credentials: %s", response.Status)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("metrics did not start: %v", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	for {
		request, _ := http.NewRequest(http.MethodGet, url, nil)
		request.SetBasicAuth("scraper", "password")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode == http.StatusOK && strings.Contains(string(body), `target="site/router"`) &&
			strings.Contains(string(body), `statistic="median"`) &&
			strings.Contains(string(body), `ashtray_runtime_status{state="ready"} 1`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("native dashboard metrics missing: %d %s", response.StatusCode, body)
		}
		time.Sleep(25 * time.Millisecond)
	}
	request, _ := http.NewRequest(http.MethodGet, "http://"+legacyAddress+"/metrics", nil)
	request.SetBasicAuth("scraper", "password")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || strings.Contains(string(body), "ashtray_dashboard_") {
		t.Fatalf("legacy metrics exposed dashboard data: %d %s (%v)", response.StatusCode, body, err)
	}
}
