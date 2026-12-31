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

	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/web"
)

func TestRRDHistoryDashboard(t *testing.T) {
	dir := t.TempDir()
	command, calls := filepath.Join(dir, "rrdtool"), filepath.Join(dir, "calls")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" > %q\nprintf 'latency\\n\\n100: 1.5\\n110: -nan\\n120: 2.5\\n'\n", calls)
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	rcfg := rrd.Config{
		BaseDir: dir, Command: command, Filename: "{host}-{field}.rrd", Field: "avg", Step: 10,
		DataSources: []string{"DS:latency:GAUGE:20:0:U"}, Archives: []string{"RRA:AVERAGE:0.5:1:1000"},
	}
	output, err := rrd.New(context.Background(), rcfg)
	if err != nil {
		t.Fatal(err)
	}
	dashboard, _ := web.NewDashboard(10)
	configureHistory(dashboard, Config{
		Probes: []fping.Probe{{Name: "latency"}}, ProbeOutputs: map[string][]string{"latency": {"rrd"}},
		RRD: map[string]rrd.Config{"rrd": rcfg},
	}, nil, map[string]*rrd.Output{"rrd": output}, nil, nil)
	if err := dashboard.Emit(message.Message{Type: "fping", Source: "latency", TS: 42, Data: []map[string]any{
		{"host": "example.com", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	if !strings.Contains(r.Body.String(), "field=avg") {
		t.Fatalf("missing RRD history button: %s", r.Body)
	}
	q := url.Values{"source": {"latency"}, "host": {"example.com"}, "field": {"avg"}}
	r = httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/history?"+q.Encode(), nil))
	if r.Code != http.StatusOK || strings.Count(r.Body.String(), "<polyline") != 2 {
		t.Fatalf("unexpected RRD history: %d %s", r.Code, r.Body)
	}
	args, err := os.ReadFile(calls)
	if err != nil || !strings.Contains(string(args), "fetch "+filepath.Join(dir, "example.com-avg.rrd")+" AVERAGE --start ") {
		t.Fatalf("unexpected RRD fetch arguments %q: %v", args, err)
	}

	rcfg.Archives = []string{"RRA:MAX:0.5:1:1000"}
	other, _ := web.NewDashboard(10)
	configureHistory(other, Config{
		Probes: []fping.Probe{{Name: "latency"}}, ProbeOutputs: map[string][]string{"latency": {"rrd"}},
		RRD: map[string]rrd.Config{"rrd": rcfg},
	}, nil, map[string]*rrd.Output{"rrd": output}, nil, nil)
	if err := other.Emit(message.Message{Type: "fping", Source: "latency", TS: 42, Data: []map[string]any{
		{"host": "example.com", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRecorder()
	other.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/history?"+q.Encode(), nil))
	if r.Code != http.StatusNotFound {
		t.Fatalf("history without an AVERAGE archive: %d", r.Code)
	}
}
