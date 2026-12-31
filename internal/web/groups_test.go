package web

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExtremeMetricValuesRenderFiniteCoordinates(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "/log", Groups: []string{"g"}}})
	for _, v := range []float64{-math.MaxFloat64, math.MaxFloat64} {
		if err := d.Emit(Message{Type: "logparse", Source: "p", TS: v, Data: []map[string]any{{"path": "/log", "value": v}}}); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?source=p&group=g", nil))
	body := r.Body.String()
	if r.Code != http.StatusOK || strings.Contains(body, "NaN") || strings.Contains(body, "Inf") ||
		!strings.Contains(body, `points="0.00,95.00 300.00,5.00"`) {
		t.Fatalf("invalid chart coordinates: %d %s", r.Code, body)
	}
	assertGraphGrids(t, body)
	r = httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/", nil))
	assertGraphGrids(t, r.Body.String())
}

func TestSmokestacksClaimDistinctTargetsInArrivalOrder(t *testing.T) {
	d, _ := NewDashboard(1)
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "a", Groups: []string{"g"}},
		{Source: "p", Host: "b", Groups: []string{"g"}},
	})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{
		{"host": "b", "loss": 1.0}, {"host": "a", "loss": 1.0},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 2, Data: []map[string]any{{"host": "b", "loss": 1.0}}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?source=p&group=g", nil))
	body := r.Body.String()
	first, second := strings.Index(body, "Latency history for b"), strings.Index(body, "Latency history for a")
	if r.Code != http.StatusOK || first < 0 || second < first ||
		strings.Count(body, "Latency history for a") != 1 || strings.Count(body, "Latency history for b") != 1 ||
		!strings.Contains(body, "No unclaimed targets.") {
		t.Fatalf("unexpected smokestacks: %d %s", r.Code, body)
	}
	assertGraphGrids(t, body)
}

func TestIndexGridPagination(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureLayout(&Layout{IndexColumns: 2, IndexRows: 2})
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"a", "b", "c", "d", "e"}}})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{{"host": "h", "loss": 1.0}}}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		path, want, absent string
	}{
		{"/", `group=d`, `group=e`},
		{"/?page=2", `group=e`, `group=d`},
		{"/fragments/targets?page=2", `group=e`, `group=d`},
	} {
		r := httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), tc.want) || strings.Contains(r.Body.String(), tc.absent) {
			t.Errorf("%s: %d %s", tc.path, r.Code, r.Body)
		}
		if tc.path == "/?page=2" && !strings.Contains(r.Body.String(), `hx-get="/fragments/targets?page=2"`) {
			t.Errorf("refresh did not preserve page: %s", r.Body)
		}
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/?page=0", nil))
	if r.Code != http.StatusBadRequest {
		t.Fatalf("invalid page status: %d", r.Code)
	}
}

func TestIndexInspectOptions(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "a", Groups: []string{"disabled"}},
		{Source: "p", Host: "b", Groups: []string{"named"}},
	})
	d.ConfigureGroupPlots([]GroupPlot{
		{Source: "p", Name: "disabled", DisableInspect: true},
		{Source: "p", Name: "named", InspectLayout: "custom"},
	})
	d.ConfigureLayout(&Layout{IndexColumns: 3, IndexRows: 3, Named: map[string][]LayoutRow{"custom": {}}})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{
		{"host": "a", "loss": 1.0}, {"host": "b", "loss": 1.0},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/fragments/targets"} {
		r := httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
		body := r.Body.String()
		if r.Code != http.StatusOK || strings.Contains(body, `group=disabled`) ||
			!strings.Contains(body, `href="/group?source=p&amp;group=named&amp;layout=custom"`) {
			t.Fatalf("%s: unexpected inspect links: %d %s", path, r.Code, body)
		}
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?source=p&group=named&layout=custom", nil))
	if r.Code != http.StatusOK {
		t.Fatalf("named inspect layout returned %d: %s", r.Code, r.Body)
	}
}

func TestGroupedLogparseChartAndDetail(t *testing.T) {
	d, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	d.ConfigureTargets([]Target{{Source: "logs", Host: "/log", Groups: []string{"service"}}})
	d.ConfigureHistory(map[string]map[string]bool{"logs": {"load": true}}, func(_ context.Context, _, _, _, _ string, _ map[string]any) (HistorySeries, error) {
		return HistorySeries{From: 1, Until: 2, Step: 1, Values: []float64{10}}, nil
	})
	if err := d.Emit(Message{Type: "logparse", Source: "logs", TS: 42, Data: []map[string]any{{
		"path": "/log", "temperature": -5.0, "load": 10.0,
	}}}); err != nil {
		t.Fatal(err)
	}
	charts := d.groupCharts()
	if len(charts) != 1 || !charts[0].ContainsMetric || len(charts[0].Series) != 2 ||
		charts[0].Series[0].Lines[0] != "0.00,5.00" || charts[0].Series[1].Lines[0] != "0.00,95.00" ||
		charts[0].Series[0].Color == charts[0].Series[1].Color {
		t.Fatalf("unexpected logparse group chart: %#v", charts)
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?source=logs&group=service", nil))
	body := r.Body.String()
	if r.Code != http.StatusOK || !strings.Contains(body, "/log / load") ||
		!strings.Contains(body, "/log / temperature") || !strings.Contains(body, ">-5</strong> temperature") ||
		strings.Contains(body, "loss</p>") || !strings.Contains(body, "History: load") ||
		!strings.Contains(body, `id="history"`) || !strings.Contains(body, `host=%2Flog`) {
		t.Fatalf("unexpected logparse group: %d %s", r.Code, body)
	}
	r = httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/history?source=logs&host=%2Flog&field=load", nil))
	if r.Code != http.StatusOK {
		t.Fatalf("history status %d: %s", r.Code, r.Body.String())
	}
	assertGraphGrids(t, r.Body.String())
}

func TestGroupPlotSelectsFpingField(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "g", Field: "loss"}})
	for i, row := range []map[string]any{
		{"host": "h", "avg": 10.0, "min": 8.0, "max": 12.0, "loss": 0.25},
		{"host": "h", "loss": 1.0},
	} {
		if err := d.Emit(Message{Type: "fping", Source: "p", TS: float64(i), Data: []map[string]any{row}}); err != nil {
			t.Fatal(err)
		}
	}
	charts := d.groupCharts()
	if len(charts) != 1 || !charts[0].ContainsMetric || len(charts[0].Series) != 1 ||
		len(charts[0].Series[0].Lines) != 1 || charts[0].Series[0].Lines[0] != "0.00,72.50 300.00,5.00" {
		t.Fatalf("unexpected loss chart: %#v", charts)
	}
}

func TestGroupPlotSelectsSmokeMedian(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "g", Field: "median"}})
	for i, row := range []map[string]any{
		{"host": "h", "avg": 10.0, "min": 5.0, "max": 15.0, "median": 5.0, "loss": 0.25},
		{"host": "h", "avg": 10.0, "min": 5.0, "max": 15.0, "median": 15.0, "loss": 0.25},
		{"host": "h", "loss": 1.0},
	} {
		if err := d.Emit(Message{Type: "fping", Source: "p", TS: float64(i), Data: []map[string]any{row}}); err != nil {
			t.Fatal(err)
		}
	}
	charts := d.groupCharts()
	if len(charts) != 1 || len(charts[0].Series) != 1 || len(charts[0].Series[0].Lines) != 1 ||
		charts[0].Series[0].Lines[0] != "0.00,65.00 150.00,5.00" {
		t.Fatalf("unexpected median chart: %#v", charts)
	}
}

func TestGroupRemainsVisibleWhenConfiguredMetricIsMissing(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "logs", Host: "/log", Groups: []string{"g"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "logs", Name: "g", Field: "missing"}})
	if err := d.Emit(Message{Type: "logparse", Source: "logs", TS: 1, Data: []map[string]any{{"path": "/log", "value": 1.0}}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?source=logs&group=g", nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "No numeric samples for this group.") {
		t.Fatalf("group with missing field: %d %s", r.Code, r.Body.String())
	}
}

func TestMTRGroupPlotsHopField(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "mtr", Host: "target", Groups: []string{"g"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "mtr", Name: "g", Field: "cnt"}})
	hop := map[string]any{"host": "hop", "loss": 1.0, "cnt": 4}
	if err := d.Emit(Message{Type: "fping_mtr", Source: "mtr", TS: 1, Data: []map[string]any{{
		"host": "target", "hops": []string{"hop", "other"}, "data": map[string]any{
			"hop": hop, "other": map[string]any{"host": "other", "loss": 1.0, "cnt": 8},
		},
	}}}); err != nil {
		t.Fatal(err)
	}
	hop["cnt"] = 100
	charts := d.groupCharts()
	if len(charts) != 1 || len(charts[0].Series) != 2 || len(charts[0].Series[0].Lines) != 1 ||
		charts[0].Series[0].Lines[0] != "0.00,50.00" || charts[0].Series[1].Lines[0] != "0.00,5.00" {
		t.Fatalf("unexpected MTR count chart: %#v", charts)
	}
}

func TestGroupedMTRChartAndDetail(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "mtr", Host: "target", Groups: []string{"route"}}})
	msg := Message{Type: "fping_mtr", Source: "mtr", TS: 42, Data: []map[string]any{{
		"host": "target",
		"hops": []string{"hop-a", "hop-b"},
		"data": map[string]any{
			"hop-a": map[string]any{"host": "hop-a", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0},
			"hop-b": map[string]any{"host": "hop-b", "loss": 1.0},
		},
	}}}
	if err := d.Emit(msg); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?source=mtr&group=route", nil))
	body := r.Body.String()
	if r.Code != http.StatusOK || !strings.Contains(body, "target / hop 1: hop-a") ||
		!strings.Contains(body, "target / hop 2: hop-b") || !strings.Contains(body, "100.0%") {
		t.Fatalf("unexpected MTR group: %d %s", r.Code, body)
	}
	charts := d.groupCharts()
	if len(charts) != 1 || len(charts[0].Series) != 2 || charts[0].Series[0].Host != "target / hop 1: hop-a" ||
		charts[0].Series[1].Host != "target / hop 2: hop-b" {
		t.Fatalf("unexpected MTR series: %#v", charts)
	}
}

func TestGroupedMultiTargetChart(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{
		{Source: "latency", Host: "a", Name: "Alpha", Color: "red", Groups: []string{"dns"}},
		{Source: "latency", Host: "b", Name: "Beta", Color: "blue", Groups: []string{"dns"}},
	})
	for _, msg := range []Message{
		{Type: "fping", Source: "latency", TS: 10, Data: []map[string]any{
			{"host": "a", "avg": 10.0, "min": 10.0, "max": 10.0, "loss": 0.0},
			{"host": "b", "avg": 20.0, "min": 20.0, "max": 20.0, "loss": 0.0},
		}},
		{Type: "fping", Source: "latency", TS: 20, Data: []map[string]any{
			{"host": "a", "loss": 1.0},
			{"host": "b", "avg": 10.0, "min": 10.0, "max": 10.0, "loss": 0.0},
		}},
	} {
		if err := d.Emit(msg); err != nil {
			t.Fatal(err)
		}
	}
	groups := d.groupCharts()
	if len(groups) != 1 || len(groups[0].Series) != 2 || groups[0].Series[0].Lines[0] != "0.00,50.00" ||
		groups[0].Series[1].Lines[0] != "0.00,5.00 300.00,50.00" {
		t.Fatalf("unexpected group plot: %#v", groups)
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/targets", nil))
	for _, expected := range []string{"latency / dns", "Alpha", "Beta", "--target-color: red", "--target-color: blue"} {
		if !strings.Contains(r.Body.String(), expected) {
			t.Errorf("missing %q in group chart: %s", expected, r.Body.String())
		}
	}
	if !strings.Contains(r.Body.String(), `href="/group?source=latency&amp;group=dns"`) {
		t.Fatalf("missing default group link: %s", r.Body)
	}
	r = httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?source=latency&group=dns", nil))
	if r.Code != http.StatusOK || strings.Count(r.Body.String(), `class="layout-panel"`) != 4 ||
		!strings.Contains(r.Body.String(), `--row-height: 75vh`) {
		t.Fatalf("unexpected default layout: %d %s", r.Code, r.Body)
	}
	for _, path := range []string{"/?source=latency.dns", "/?layout=detail&source=latency.dns", "/view/detail/latency.dns"} {
		r = httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "latency / dns") {
			t.Errorf("%s: %d %s", path, r.Code, r.Body)
		}
	}
	for _, path := range []string{"/?layout=custom&source=latency.dns", "/view/custom/latency.dns", "/view/detail/bad"} {
		r = httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
		if r.Code != http.StatusNotFound {
			t.Errorf("%s: expected 404, got %d", path, r.Code)
		}
	}
}
