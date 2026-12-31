package web

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestGraphsrvFpingRPC(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{
		{Source: "latency", Host: "a", Groups: []string{"dns"}},
		{Source: "latency", Host: "b", Groups: []string{"dns"}},
		{Source: "latency", Host: "c", Groups: []string{"other"}},
	})
	first := map[string]any{"host": "a", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0, "cnt": 2, "data": []float64{1, 3}}
	for _, msg := range []Message{
		{Type: "fping", Source: "latency", TS: 10, Data: []map[string]any{
			first, {"host": "b", "loss": 1.0, "cnt": 2},
			{"host": "c", "loss": 1.0, "cnt": 2},
		}},
		{Type: "fping", Source: "latency", TS: 20, Data: []map[string]any{
			{"host": "a", "loss": 1.0, "cnt": 2},
		}},
	} {
		if err := d.Emit(msg); err != nil {
			t.Fatal(err)
		}

	}
	first["cnt"] = 100
	first["data"].([]float64)[0] = 100
	handler := d.Handler()
	r := httptest.NewRecorder()
	handler.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/targets?source=latency.dns", nil))
	var targets struct {
		Meta map[string]string `json:"meta"`
		Data []string          `json:"data"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &targets); err != nil {
		t.Fatal(err)
	}
	if r.Code != http.StatusOK || len(targets.Meta) != 0 || !reflect.DeepEqual(targets.Data, []string{"a", "b"}) {
		t.Fatalf("unexpected targets: %s", r.Body)
	}
	form := url.Values{"source": {"latency.dns"}, "targets": {"all"}, "ts_a": {"10"}}
	req := httptest.NewRequest(http.MethodPost, "/graph_data", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r = httptest.NewRecorder()
	handler.ServeHTTP(r, req)
	var graphs struct {
		Meta map[string]string  `json:"meta"`
		Data [][]map[string]any `json:"data"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &graphs); err != nil {
		t.Fatal(err)
	}
	if len(graphs.Meta) != 0 || len(graphs.Data) != 2 || len(graphs.Data[0]) != 1 ||
		graphs.Data[0][0]["id"] != "b" || graphs.Data[1][0]["id"] != "a" ||
		graphs.Data[1][0]["time"] != float64(20000) {
		t.Fatalf("unexpected filtered graph data: %s", r.Body)
	}
	r = httptest.NewRecorder()
	handler.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/graph_data?source=latency.dns&targets=a", nil))
	if err := json.Unmarshal(r.Body.Bytes(), &graphs); err != nil {
		t.Fatal(err)
	}
	if len(graphs.Data) != 1 || len(graphs.Data[0]) != 2 || graphs.Data[0][0]["cnt"] != float64(2) ||
		!reflect.DeepEqual(graphs.Data[0][0]["data"], []any{float64(1), float64(3)}) {
		t.Fatalf("graph data was not isolated from caller or filtering failed: %s", r.Body)
	}
}

func TestGraphsrvMTRRPC(t *testing.T) {
	d, _ := NewDashboard(2)
	d.ConfigureTargets([]Target{{Source: "mtr", Host: "target", Groups: []string{"route"}}})
	hop := map[string]any{"host": "hop", "loss": 1.0}
	row := map[string]any{"host": "target", "hops": []string{"hop"}, "data": map[string]any{"hop": hop}}
	for _, ts := range []float64{1, 2, 3} {
		if err := d.Emit(Message{Type: "fping_mtr", Source: "mtr", TS: ts, Data: []map[string]any{row}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Emit(Message{Type: "fping_mtr", Source: "mtr", TS: 4, Data: []map[string]any{row, {"host": "bad"}}}); err == nil {
		t.Fatal("expected invalid MTR message to be rejected")
	}
	hop["loss"] = 0.0
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/targets?source=mtr.route", `"data":["target"]`},
		{"/graph_data?source=mtr.route&targets=all&ts_target=2", `"time":3000`},
	} {
		r := httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), tc.want) {
			t.Fatalf("%s: %d %s", tc.path, r.Code, r.Body)
		}
		if strings.Contains(tc.path, "graph_data") && (!strings.Contains(r.Body.String(), `"loss":1`) ||
			strings.Contains(r.Body.String(), `"time":2000`) || strings.Contains(r.Body.String(), `"time":4000`)) {
			t.Fatalf("unexpected MTR snapshot: %s", r.Body)
		}
	}
}

func TestGraphsrvLogparseRPC(t *testing.T) {
	d, _ := NewDashboard(2)
	d.ConfigureTargets([]Target{{Source: "geth", Host: "/var/geth.log", Groups: []string{"test"}}})
	for i, row := range []map[string]any{
		{"path": "/var/geth.log", "blocks": 1, "bps": 1.0},
		{"path": "/var/geth.log", "blocks": 2, "bps": 2.0},
		{"path": "/var/geth.log", "blocks": 3},
	} {
		if err := d.Emit(Message{Type: "logparse", Source: "geth", TS: float64(i + 1), Data: []map[string]any{row}}); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/graph_data?source=geth.test&targets=all", nil))
	var response struct {
		Meta map[string]string  `json:"meta"`
		Data [][]map[string]any `json:"data"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Meta) != 0 || len(response.Data) != 1 || len(response.Data[0]) != 2 ||
		response.Data[0][0]["blocks"] != float64(2) || response.Data[0][1]["blocks"] != float64(3) ||
		response.Data[0][0]["id"] != "/var/geth.log" || response.Data[0][1]["time"] != float64(3000) {
		t.Fatalf("unexpected logparse data: %s", r.Body)
	}
}

func TestPerTypeHistoryLimits(t *testing.T) {
	d, _ := NewDashboard(5)
	if err := d.ConfigureTypeLimits(map[string]int{"fping": 1, "logparse": 2, "fping_mtr": 1}); err != nil {
		t.Fatal(err)
	}
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "h", Groups: []string{"g"}},
		{Source: "log", Host: "/log", Groups: []string{"g"}},
		{Source: "mtr", Host: "target", Groups: []string{"g"}},
	})
	for i := 1; i <= 3; i++ {
		for _, msg := range []Message{
			{Type: "fping", Source: "p", TS: float64(i), Data: []map[string]any{{"host": "h", "loss": 1.0}}},
			{Type: "logparse", Source: "log", TS: float64(i), Data: []map[string]any{{"path": "/log", "value": i}}},
			{Type: "fping_mtr", Source: "mtr", TS: float64(i), Data: []map[string]any{{"host": "target", "hops": []string{"h"}, "data": map[string]any{"h": map[string]any{"host": "h", "loss": 1.0}}}}},
		} {
			if err := d.Emit(msg); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		source string
		count  int
	}{
		{"p.g", 1}, {"log.g", 2}, {"mtr.g", 1},
	} {
		histories, err := d.groupHistory(tc.source)
		if err != nil {
			t.Fatal(err)
		}
		for _, points := range histories {
			if len(points) != tc.count {
				t.Errorf("%s retained %d points, want %d", tc.source, len(points), tc.count)
			}
		}
		if len(histories) != 1 {
			t.Errorf("%s has %d histories", tc.source, len(histories))
		}
	}
}

func TestLogparseStringRecordsAndMetricEviction(t *testing.T) {
	d, _ := NewDashboard(2)
	d.ConfigureTargets([]Target{{Source: "logs", Host: "/log", Groups: []string{"g"}}})
	for i, row := range []map[string]any{
		{"path": "/log", "value": 2},
		{"path": "/log", "state": "starting"},
		{"path": "/log", "state": "<ready>", "ok": true},
	} {
		if err := d.Emit(Message{Type: "logparse", Source: "logs", TS: float64(i + 1), Data: []map[string]any{row}}); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/graph_data?source=logs.g&targets=all", nil))
	var response struct {
		Data [][]map[string]any `json:"data"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &response); err != nil || len(response.Data) != 1 ||
		len(response.Data[0]) != 2 || response.Data[0][0]["state"] != "starting" ||
		response.Data[0][1]["state"] != "<ready>" || response.Data[0][1]["ok"] != true {
		t.Fatalf("unexpected string records: %s (%v)", r.Body, err)
	}
	if cards := d.cards(); len(cards) != 1 || cards[0].keyMetric != "ok" {
		t.Fatalf("expired metric still displayed: %#v", d.cards())
	}
	r = httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?source=logs&group=g", nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "/log / ok") ||
		!strings.Contains(r.Body.String(), "&lt;ready&gt;") || !strings.Contains(r.Body.String(), "<strong>ok</strong>: true") {
		t.Fatalf("missing empty group: %d %s", r.Code, r.Body)
	}
}

func TestLogparseBooleanGraph(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "logs", Host: "/log", Groups: []string{"g"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "logs", Name: "g", Field: "ok"}})
	for i, value := range []bool{false, true} {
		if err := d.Emit(Message{Type: "logparse", Source: "logs", TS: float64(i + 1), Data: []map[string]any{{"path": "/log", "ok": value}}}); err != nil {
			t.Fatal(err)
		}
	}
	groups := d.groupCharts()
	if len(groups) != 1 || len(groups[0].Series) != 1 || len(groups[0].Series[0].Lines) != 1 ||
		groups[0].Series[0].Lines[0] != "0.00,95.00 300.00,5.00" {
		t.Fatalf("unexpected boolean graph: %#v", groups)
	}
}

func TestLogparseJSONNumericGraph(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "logs", Host: "/log", Groups: []string{"g"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "logs", Name: "g", Field: "value"}})
	for i, value := range []any{uint32(0), json.Number("5")} {
		if err := d.Emit(Message{Type: "logparse", Source: "logs", TS: float64(i + 1), Data: []map[string]any{{"path": "/log", "value": value}}}); err != nil {
			t.Fatal(err)
		}
	}
	groups := d.groupCharts()
	if len(groups) != 1 || len(groups[0].Series) != 1 || len(groups[0].Series[0].Lines) != 1 ||
		groups[0].Series[0].Lines[0] != "0.00,95.00 300.00,5.00" {
		t.Fatalf("unexpected numeric graph: %#v", groups)
	}
}

func TestGraphsrvRPCRejectsOverflowTimestamp(t *testing.T) {
	d, _ := NewDashboard(1)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: math.MaxFloat64, Data: []map[string]any{
		{"host": "h", "loss": 1.0},
	}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/graph_data?source=p.g&targets=all", nil))
	var response struct {
		Meta map[string]string `json:"meta"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &response); err != nil || response.Meta["error"] == "" {
		t.Fatalf("expected RPC error for out-of-range timestamp: %s (%v)", r.Body, err)
	}
}

func TestGraphsrvRPCErrors(t *testing.T) {
	d, _ := NewDashboard(5)
	for _, path := range []string{
		"/targets", "/targets?source=missing.group", "/graph_data?source=bad",
		"/graph_data?source=latency.dns&ts_a=invalid",
	} {
		r := httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
		var response struct {
			Meta map[string]string `json:"meta"`
		}
		if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &response) != nil || response.Meta["error"] == "" {
			t.Fatalf("%s: expected RPC error, got %d %s", path, r.Code, r.Body)
		}
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodPut, "/graph_data", nil))
	if r.Code != http.StatusMethodNotAllowed {
		t.Fatalf("unexpected method status %d", r.Code)
	}
}
