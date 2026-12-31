package app

import (
	"context"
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
	"github.com/rpinz/ashtray/internal/graphite"
	"github.com/rpinz/ashtray/internal/logparse"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/web"
	"github.com/rpinz/ashtray/internal/whisper"
)

func TestHistoryBackendSampleTimeAlignment(t *testing.T) {
	dir := t.TempDir()
	command := filepath.Join(dir, "rrdtool")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'value\\n\\n100: 1\\n110: 2\\n120: 3\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	rcfg := rrd.Config{Command: command, Filename: "history.rrd", Field: "avg", Step: 10,
		DataSources: []string{"DS:value:GAUGE:20:0:U"}, Archives: []string{"RRA:AVERAGE:0.5:1:1000"}}
	rstore, err := rrd.New(context.Background(), rcfg)
	if err != nil {
		t.Fatal(err)
	}
	wcfg := whisper.Config{BaseDir: dir, Filename: "history.wsp", Field: "avg", Retention: []string{"60s:1d"},
		AggregationMethod: "average", XFilesFactor: 0.5}
	wstore, err := whisper.New(wcfg)
	if err != nil {
		t.Fatal(err)
	}
	msg := message.Message{Type: "fping", Source: "p", TS: float64(time.Now().Unix() - 300),
		Data: []map[string]any{{"host": "h", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0}}}
	if err := wstore.Emit(msg); err != nil {
		t.Fatal(err)
	}
	for _, backend := range []string{"rrd", "whisper"} {
		t.Run(backend, func(t *testing.T) {
			dashboard, _ := web.NewDashboard(5)
			cfg := Config{Probes: []fping.Probe{{Name: "p"}}, ProbeOutputs: map[string][]string{"p": {backend}},
				RRD: map[string]rrd.Config{"rrd": rcfg}, Whisper: map[string]whisper.Config{"whisper": wcfg}}
			configureHistory(dashboard, cfg, map[string]*whisper.Output{"whisper": wstore}, map[string]*rrd.Output{"rrd": rstore}, nil, nil)
			if err := dashboard.Emit(msg); err != nil {
				t.Fatal(err)
			}
			whisperFirst := func() int64 {
				now := time.Now().Unix()
				series, err := wstore.Get("history.wsp", now-3600, now)
				if err != nil {
					t.Fatal(err)
				}
				return series.From
			}
			before := whisperFirst()
			response := httptest.NewRecorder()
			dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/history?source=p&host=h&field=avg", nil))
			after := whisperFirst()
			body := response.Body.String()
			if response.Code != http.StatusOK {
				t.Fatalf("history status %d: %s", response.Code, body)
			}
			if backend == "rrd" {
				if !strings.Contains(body, `datetime="1970-01-01T00:01:40Z"`) ||
					!strings.Contains(body, `datetime="1970-01-01T00:02:00Z"`) {
					t.Fatalf("RRD sample ticks: %s", body)
				}
			} else if !strings.Contains(body, `datetime="`+time.Unix(before, 0).UTC().Format(time.RFC3339)+`"`) &&
				!strings.Contains(body, `datetime="`+time.Unix(after, 0).UTC().Format(time.RFC3339)+`"`) {
				t.Fatalf("Whisper first sample tick: %s", body)
			}
		})
	}
}

func TestGraphiteHistoryDashboard(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("target") != "ashtray.latency.8_8_8_8.avg" || r.URL.Query().Get("from") != "-1d" {
			t.Errorf("unexpected Graphite request: %s", r.URL)
		}

		_, _ = w.Write([]byte("metric,100,130,10|1.5,None,2.5"))
	}))
	defer server.Close()
	dashboard, _ := web.NewDashboard(10)
	cfg := Config{
		Probes:       []fping.Probe{{Name: "latency", Interval: time.Second}},
		ProbeOutputs: map[string][]string{"latency": {"vodka", "graphite"}},
		Graphite: map[string]graphite.Output{"graphite": {
			HTTPURL: server.URL, Prefix: "ashtray", Filename: "{source}-{host}-{field}", Field: "avg",
		}},
	}
	configureHistory(dashboard, cfg, nil, nil, nil, nil)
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

func TestCommandGraphiteHistory(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("target"); got != "ashtray.command.custom.example_com.avg" {
			t.Errorf("unexpected Graphite target %q", got)
		}
		_, _ = w.Write([]byte("metric,100,120,10|1,2"))
	}))
	defer server.Close()
	dashboard, _ := web.NewDashboard(10)
	cfg := Config{
		CommandProbes: []command.Probe{{Name: "custom"}},
		ProbeOutputs:  map[string][]string{"custom": {"vodka", "graphite"}},
		Graphite: map[string]graphite.Output{"graphite": {
			HTTPURL: server.URL, Prefix: "ashtray", Filename: "{type}-{source}-{host}-{field}", Field: "avg",
		}},
	}
	configureHistory(dashboard, cfg, nil, nil, nil, nil)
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
}

func TestLogHistoryFilenameUsesLatestMetricRow(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("target"); got != "ashtray.logs.worker.9007199254740993.True.load" {
			t.Errorf("unexpected Graphite target %q", got)
		}
		_, _ = w.Write([]byte("metric,100,120,10|1,2"))
	}))
	defer server.Close()
	dashboard, _ := web.NewDashboard(10)
	cfg := Config{
		LogProbes:    []logparse.Config{{Name: "logs"}},
		ProbeOutputs: map[string][]string{"logs": {"vodka", "graphite"}},
		Graphite: map[string]graphite.Output{"graphite": {
			HTTPURL: server.URL, Prefix: "ashtray", Filename: "{source}-{service}-{instance}-{load}-{field}", Field: "load",
		}},
	}
	configureHistory(dashboard, cfg, nil, nil, nil, nil)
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
}

func TestPingHistoryForConfiguredFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("target"); got != "ashtray.latency.example_com.loss" {
			t.Errorf("unexpected Graphite target %q", got)
		}
		_, _ = w.Write([]byte("metric,100,120,10|0.5,1"))
	}))
	defer server.Close()
	dashboard, _ := web.NewDashboard(10)
	cfg := Config{
		Probes:       []fping.Probe{{Name: "latency"}},
		ProbeOutputs: map[string][]string{"latency": {"vodka", "loss", "min", "unsupported"}},
		Graphite: map[string]graphite.Output{
			"loss":        {HTTPURL: server.URL, Prefix: "ashtray", Filename: "{source}-{host}-{field}", Field: "loss"},
			"min":         {HTTPURL: server.URL, Prefix: "ashtray", Filename: "{source}-{host}-{field}", Field: "min"},
			"unsupported": {HTTPURL: server.URL, Prefix: "ashtray", Filename: "{source}-{host}-{field}", Field: "other"},
		},
	}
	configureHistory(dashboard, cfg, nil, nil, nil, nil)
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
	for _, field := range []string{"avg", "other"} {
		q.Set("field", field)
		r = httptest.NewRecorder()
		dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/history?"+q.Encode(), nil))
		if r.Code != http.StatusNotFound {
			t.Fatalf("field %s status = %d", field, r.Code)
		}
	}
}
