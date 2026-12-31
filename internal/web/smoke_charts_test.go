package web

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSmokeChartSorterSemantics(t *testing.T) {
	tests := []struct {
		sorter, raw string
		loss        float64
		value, rank float64
		ok          bool
	}{
		{"StdDev", `{"cnt":3,"data":[1000,2000,3000],"median":2000}`, 0, math.Sqrt(2.0 / 3), math.Sqrt(2.0 / 3), true},
		{"Max", `{"cnt":3,"data":[1000,2000,3000],"median":2000}`, 0, 3, 3, true},
		{"Median", `{"cnt":3,"data":[1000,2000,3000],"median":2000}`, 0, 2, 2, true},
		{"Loss", `{"cnt":4,"data":[1000,2000]}`, .5, 2, 2, true},
		{"Loss", `{"cnt":3,"data":[]}`, 1, 3, 3, true},
		{"Loss", `{"cnt":1,"data":[0]}`, 0, 0, -1, true},
		{"Max", `{"cnt":1,"data":[0]}`, 0, 0, -1, true},
		{"Median", `{"cnt":1,"data":[0],"median":0}`, 0, 0, -1, true},
		{"StdDev", `{"cnt":1,"data":[0]}`, 0, 0, 0, true},
		{"Median", `{"cnt":1,"data":[0]}`, 0, 0, 0, false},
		{"Max", `{"cnt":3,"data":[]}`, 1, 0, 0, false},
		{"Loss", `{"cnt":4,"data":[1]}`, 0, 0, 0, false},
	}

	for _, tt := range tests {
		value, rank, ok := smokeChartValue(tt.sorter, smokeChartSample{Raw: json.RawMessage(tt.raw), Loss: tt.loss})
		if ok != tt.ok || math.Abs(value-tt.value) > 1e-12 || math.Abs(rank-tt.rank) > 1e-12 {
			t.Errorf("%s %s: got %g %g %v", tt.sorter, tt.raw, value, rank, ok)
		}
	}
}

func TestSmokeChartsLatestSamplesAndValidation(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"a": "ha", "b": "hb", "absent": "hc", "hidden": "hs"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "a~edge", LocalSource: "a", Host: "ha", Sender: "<edge>"}})
	d.ConfigureTargets([]Target{{Source: "a", Host: "ha", Name: "<local>"}})
	d.ConfigureTargetTree([]TargetNode{{Source: "hidden", Group: "targets", Hidden: true}})
	for _, msg := range []Message{
		{Type: "fping", Source: "a", TS: 10, Data: []map[string]any{{"host": "ha", "cnt": 2, "data": []float64{1, 3}, "median": 3.0, "min": 1.0, "max": 3.0, "avg": 2.0, "loss": 0.0}}},
		{Type: "fping", Source: "b", TS: 20, Data: []map[string]any{{"host": "hb", "cnt": 2, "data": []float64{}, "loss": 1.0}}},
		{Type: "fping", Source: "a~edge", TS: 30, Data: []map[string]any{{"host": "ha", "cnt": 2, "data": []float64{4}, "median": 4.0, "min": 4.0, "max": 4.0, "avg": 4.0, "loss": 0.5}}},
	} {
		if err := d.Emit(msg); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.ConfigureSmokeCharts([]SmokeChart{{Menu: "Loss", Title: "<Losers>", Sorter: "Loss", Format: "Lost %f", Entries: 2},
		{Menu: "Median", Title: "Median", Sorter: "Median"}}); err != nil {
		t.Fatal(err)
	}
	d.ConfigureSmokeChartHeading("Networks", "<Rankings>")
	for _, invalid := range []SmokeChart{
		{Menu: "x", Title: "x", Sorter: "Custom"},
		{Menu: "x", Title: "x", Sorter: "Loss", Format: "%s"},
		{Menu: "x", Title: "x", Sorter: "Loss", Format: "%f %f"},
		{Menu: "x", Title: "x", Sorter: "Loss", Entries: 1001},
	} {
		if err := d.ConfigureSmokeCharts([]SmokeChart{invalid}); err == nil {
			t.Fatalf("accepted invalid chart: %#v", invalid)
		}
	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-charts", nil))
	body := response.Body.String()
	for _, want := range []string{"&lt;Rankings&gt;", "&lt;Losers&gt;", "&lt;local&gt; / &lt;edge&gt;", "Lost 2.000000", "Lost 1.000000",
		"1970-01-01T00:00:20Z", "no live or persisted value available", "timestamps may be stale"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q: %s", want, body)
		}
	}
	if response.Code != http.StatusOK || strings.Index(body, "Lost 2.000000") > strings.Index(body, "Lost 1.000000") ||
		strings.Contains(body, "hs") || strings.Contains(body, "<edge>") {
		t.Fatalf("invalid chart ordering or escaping: %d %s", response.Code, body)
	}
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(response.Body.String(), `href="/smoke-charts">Networks</a>`) {
		t.Fatal("configured charts are not reachable from dashboard")
	}
}

func TestSmokeChartHistoryRestartAndLiveOverride(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"a": "ha", "b": "hb", "absent": "hc", "hidden": "hs"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "a~edge", LocalSource: "a", Host: "ha", Sender: "edge"}})
	d.ConfigureTargetTree([]TargetNode{{Source: "hidden", Group: "targets", Hidden: true}})
	if err := d.ConfigureSmokeCharts([]SmokeChart{{Menu: "Median", Title: "Median", Sorter: "Median"}}); err != nil {
		t.Fatal(err)
	}
	row := func(host string, latency float64) map[string]any {
		return map[string]any{"host": host, "cnt": 1, "data": []float64{latency}, "median": latency,
			"min": latency, "max": latency, "avg": latency, "loss": 0.0}
	}
	cached := []Message{
		{Type: "fping", Source: "a", TS: 1700000000, Data: []map[string]any{row("ha", 10)}},
		{Type: "fping", Source: "a~edge", TS: 1700000001, Data: []map[string]any{row("ha", 20)}},
		{Type: "fping", Source: "b", TS: 1700000002, Data: []map[string]any{row("hb", 30)}},
		{Type: "fping", Source: "hidden", TS: 1700000003, Data: []map[string]any{row("hs", 40)}},
	}
	if err := d.ConfigureSmokeChartHistory(cached); err != nil {
		t.Fatal(err)
	}
	if len(d.targets) != 0 || len(d.firstSeen) != 0 {
		t.Fatal("restored chart history altered live data")
	}
	page := func() string {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-charts", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("chart page: %d %s", response.Code, response.Body)
		}
		return response.Body.String()
	}
	body := page()
	for _, want := range []string{"0.03 s", "0.02 s", "0.01 s", "persisted RRD sample", "2023-11-14T22:13:20Z", "no live or persisted value available"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q: %s", want, body)
		}
	}
	if strings.Contains(body, "hs") || strings.Contains(body, "1970-01-01") ||
		strings.Index(body, "0.03 s") > strings.Index(body, "0.02 s") || strings.Index(body, "0.02 s") > strings.Index(body, "0.01 s") {
		t.Fatalf("incorrect ranking or hidden/unknown data: %s", body)
	}
	for _, msg := range []Message{
		{Type: "fping", Source: "a", TS: 1699999999, Data: []map[string]any{row("ha", 99)}},
		{Type: "fping", Source: "b", TS: 1700000004, Data: []map[string]any{row("hb", 5)}},
		{Type: "fping", Source: "b", TS: 1700000003, Data: []map[string]any{row("hb", 99)}},
	} {
		if err := d.Emit(msg); err != nil {
			t.Fatal(err)
		}
	}
	body = page()
	if !strings.Contains(body, "0.01 s") || !strings.Contains(body, "0.005 s") || strings.Contains(body, "0.099 s") ||
		strings.Count(body, "persisted RRD sample</li>") != 2 {
		t.Fatalf("older live data won or persisted indicator incorrect: %s", body)
	}
	if err := d.Emit(Message{Type: "fping", Source: "a", TS: 1700000000, Data: []map[string]any{row("ha", 8)}}); err != nil {
		t.Fatal(err)
	}
	if body = page(); !strings.Contains(body, "0.008 s") || strings.Contains(body, "0.01 s") {
		t.Fatalf("live sample did not win equal timestamp: %s", body)
	}

	for _, bad := range []Message{
		{Type: "fping", Source: "a", TS: 1, Data: []map[string]any{row("ha", 1)}},
		{Type: "fping", Source: "a", TS: 0, Data: []map[string]any{row("ha", 1)}},
		{Type: "command", Source: "a", TS: 1, Data: []map[string]any{row("ha", 1)}},
		{Type: "fping", Source: "a", TS: 1, Data: []map[string]any{row("wrong", 1)}},
		{Type: "fping", Source: "a", TS: 1, Data: []map[string]any{{"host": "ha", "cnt": 1, "data": []float64{}, "loss": nil}}},
	} {
		if err := d.ConfigureSmokeChartHistory([]Message{cached[0], bad}); err == nil {
			t.Fatalf("accepted invalid cached sample: %#v", bad)
		}
	}
	if body = page(); !strings.Contains(body, "0.02 s") {
		t.Fatal("invalid configuration replaced prior history")
	}
}
