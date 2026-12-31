package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/command"
	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/logparse"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/web"
)

func writeTestRRDTool(t *testing.T, path string) {
	t.Helper()
	const script = `#!/bin/sh
case "$1" in
create) : > "$2" ;;
update) printf '%s\n' "$3" >> "$2.updates" ;;
fetch)
    printf '%s\n' "$*" > "$2.fetch"
    printf 'latency\n\n100: 1.5\n110: -nan\n120: 2.5\n'
    ;;
*) exit 1 ;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}

func waitForRRDUpdate(t *testing.T, filename, value string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(filename + ".updates")
		if err == nil && strings.Contains(string(data), ":"+value+"\n") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected RRD update %s for %s, got %q: %v", value, filename, data, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func newRRDHistoryDashboard(t *testing.T, cfg Config, source, filename string, fields ...string) (*web.Dashboard, string) {
	t.Helper()
	dir := t.TempDir()
	tool := filepath.Join(dir, "rrdtool")
	writeTestRRDTool(t, tool)
	cfg.ProbeOutputs = map[string][]string{source: {"vodka"}}
	cfg.RRD = make(map[string]rrd.Config)
	stores := make(map[string]*rrd.Output)
	for _, field := range fields {
		name := "rrd_" + field
		cfg.ProbeOutputs[source] = append(cfg.ProbeOutputs[source], name)
		cfg.RRD[name] = rrd.Config{BaseDir: dir, Command: tool, Filename: filename, Field: field, Step: 10,
			DataSources: []string{"DS:latency:GAUGE:20:0:U"}, Archives: []string{"RRA:AVERAGE:0.5:1:1000"}}
		store, err := rrd.New(context.Background(), cfg.RRD[name])
		if err != nil {
			t.Fatal(err)
		}
		stores[name] = store
	}
	dashboard, err := web.NewDashboard(10)
	if err != nil {
		t.Fatal(err)
	}
	configureHistory(dashboard, cfg, stores, nil, nil)
	return dashboard, dir
}

func TestRRDHistorySampleTimeAlignment(t *testing.T) {
	dashboard, _ := newRRDHistoryDashboard(t, Config{Probes: []fping.Probe{{Name: "p"}}}, "p", "history.rrd", "avg")
	msg := message.Message{Type: "fping", Source: "p", TS: float64(time.Now().Unix() - 300),
		Data: []map[string]any{{"host": "h", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0}}}
	if err := dashboard.Emit(msg); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/history?source=p&host=h&field=avg", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK {
		t.Fatalf("history status %d: %s", response.Code, body)
	}
	if !strings.Contains(body, `datetime="1970-01-01T00:01:40Z"`) ||
		!strings.Contains(body, `datetime="1970-01-01T00:02:00Z"`) {
		t.Fatalf("RRD sample ticks: %s", body)
	}
}

func TestDashboardHistoryRanges(t *testing.T) {
	dashboard, dir := newRRDHistoryDashboard(t, Config{Probes: []fping.Probe{{Name: "latency"}}},
		"latency", "{source}-{host}-{field}.rrd", "avg")
	if err := dashboard.Emit(message.Message{Type: "fping", Source: "latency", TS: 42, Data: []map[string]any{
		{"host": "8.8.8.8", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	if !strings.Contains(r.Body.String(), `hx-get="/history?source=latency&amp;host=8.8.8.8&amp;field=avg"`) {
		t.Fatalf("missing history button: %s", r.Body.String())
	}
	q := url.Values{"source": {"latency"}, "host": {"8.8.8.8"}, "field": {"avg"}, "range": {"1d"}}
	r = httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/history?"+q.Encode(), nil))
	if r.Code != http.StatusOK || strings.Count(r.Body.String(), "<polyline") != 2 || !strings.Contains(r.Body.String(), "History: 8.8.8.8 / avg") {
		t.Fatalf("unexpected history: %d %s", r.Code, r.Body.String())
	}
	args, err := os.ReadFile(filepath.Join(dir, "latency-8.8.8.8-avg.rrd.fetch"))
	if err != nil {
		t.Fatal(err)
	}
	_, bounds, _ := strings.Cut(string(args), " AVERAGE ")
	var start, end int64
	if _, err := fmt.Sscanf(bounds, "--start %d --end %d", &start, &end); err != nil || end-start != 86400 {
		t.Fatalf("expected one day of history, got %q: %v", args, err)
	}
	q.Set("host", "unknown")
	r = httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/history?"+q.Encode(), nil))
	if r.Code != http.StatusNotFound {
		t.Fatalf("unknown target status = %d", r.Code)
	}
	q.Set("range", "100years")
	r = httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/history?"+q.Encode(), nil))
	if r.Code != http.StatusBadRequest {
		t.Fatalf("unsupported range status = %d", r.Code)
	}
}

func TestCommandRRDHistory(t *testing.T) {
	dashboard, dir := newRRDHistoryDashboard(t, Config{CommandProbes: []command.Probe{{Name: "custom"}}},
		"custom", "{type}-{source}-{host}-{field}.rrd", "avg")
	if err := dashboard.Emit(message.Message{Type: "command", Source: "custom", TS: 42, Data: []map[string]any{
		{"host": "example.com", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	if !strings.Contains(r.Body.String(), `hx-get="/history?source=custom&amp;host=example.com&amp;field=avg"`) {
		t.Fatalf("missing history button: %s", r.Body)
	}
	r = httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/history?source=custom&host=example.com&field=avg", nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "<polyline") {
		t.Fatalf("unexpected command history: %d %s", r.Code, r.Body)
	}
	if _, err := os.Stat(filepath.Join(dir, "command-custom-example.com-avg.rrd.fetch")); err != nil {
		t.Fatal(err)
	}
}

func TestLogHistoryFilenameUsesLatestMetricRow(t *testing.T) {
	dashboard, dir := newRRDHistoryDashboard(t, Config{LogProbes: []logparse.Config{{Name: "logs"}}},
		"logs", "{source}-{service}-{instance}-{load}-{field}.rrd", "load")
	for _, row := range []map[string]any{
		{"path": "/tmp/log", "service": "worker", "instance": int64(9007199254740993), "load": true},
		{"path": "/tmp/log", "service": "other"},
	} {
		if err := dashboard.Emit(message.Message{Type: "logparse", Source: "logs", TS: 42, Data: []map[string]any{row}}); err != nil {
			t.Fatal(err)
		}
	}
	q := url.Values{"source": {"logs"}, "host": {"/tmp/log"}, "field": {"load"}}
	r := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/history?"+q.Encode(), nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "<polyline") {
		t.Fatalf("unexpected log history: %d %s", r.Code, r.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "logs-worker-9007199254740993-True-load.rrd.fetch")); err != nil {
		t.Fatal(err)
	}
}

func TestPingHistoryForConfiguredFields(t *testing.T) {
	dashboard, dir := newRRDHistoryDashboard(t, Config{Probes: []fping.Probe{{Name: "latency"}}},
		"latency", "{source}-{host}-{field}.rrd", "loss", "min", "other")
	if err := dashboard.Emit(message.Message{Type: "fping", Source: "latency", TS: 42, Data: []map[string]any{
		{"host": "example.com", "loss": 1.0},
	}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	for _, field := range []string{"loss", "min"} {
		if !strings.Contains(r.Body.String(), "field="+field+`"`) {
			t.Errorf("missing %s history button: %s", field, r.Body.String())
		}
	}
	if strings.Contains(r.Body.String(), `field=avg"`) {
		t.Fatal("unconfigured avg history button")
	}
	if strings.Contains(r.Body.String(), `field=other"`) {
		t.Fatal("unsupported ping history button")
	}
	q := url.Values{"source": {"latency"}, "host": {"example.com"}, "field": {"loss"}}
	r = httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/history?"+q.Encode(), nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "History: example.com / loss") {
		t.Fatalf("unexpected loss history: %d %s", r.Code, r.Body.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "latency-example.com-loss.rrd.fetch")); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"avg", "other"} {
		q.Set("field", field)
		r = httptest.NewRecorder()
		dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/history?"+q.Encode(), nil))
		if r.Code != http.StatusNotFound {
			t.Fatalf("field %s status = %d", field, r.Code)
		}
	}
}
