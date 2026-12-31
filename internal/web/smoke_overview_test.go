package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSmokeOverviewUsesDistributionForSingleTarget(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median", Presentation: &GraphPresentation{FormatY: "ms"}}})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, nil)
	for i, row := range []map[string]any{
		{"host": "h", "cnt": 3, "data": []float64{1, 2, 9}, "min": 1.0, "max": 9.0, "avg": 4.0, "median": 2.0, "loss": 0.0},
		{"host": "h", "cnt": 3, "data": []float64{}, "loss": 1.0},
		{"host": "h", "cnt": 3, "data": []float64{1, 2, 8}, "min": 1.0, "max": 8.0, "avg": 4.0, "median": 2.0, "loss": 0.0},
	} {
		if err := d.Emit(Message{Type: "fping", Source: "p", TS: []float64{1, 2, 11}[i], Data: []map[string]any{row}}); err != nil {
			t.Fatal(err)
		}

	}
	charts := d.groupCharts()
	if len(charts) != 1 || len(charts[0].Smoke) != 3 || charts[0].Smoke[1].X != "30.00" || len(charts[0].SmokeMedianLines) != 0 ||
		charts[0].Minimum != "0.00ms" || charts[0].Maximum != "9.00ms" {
		t.Fatalf("unexpected smoke overview: %#v", charts)
	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/targets", nil))
	body := response.Body.String()
	for _, expected := range []string{`aria-label="Smoke latency distribution`, `class="smoke-layer"`, `class="smoke-loss"`, "Reply distribution"} {
		if !strings.Contains(body, expected) {
			t.Errorf("missing %q in %s", expected, body)
		}
	}
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "h", Groups: []string{"targets"}},
		{Source: "p", Host: "other", Groups: []string{"targets"}},
	})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 4, Data: []map[string]any{
		{"host": "other", "cnt": 1, "data": []float64{4}, "min": 4.0, "max": 4.0, "avg": 4.0, "median": 4.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	if charts = d.groupCharts(); len(charts) != 1 || len(charts[0].Smoke) != 0 {
		t.Fatalf("multi-target overview must retain its shared line chart: %#v", charts)
	}
}

func TestSmokeOverviewFallsBackForMissingSampleDetails(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, nil)
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{
		{"host": "h", "min": 1.0, "max": 2.0, "avg": 1.5, "median": 1.5, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	charts := d.groupCharts()
	if len(charts) != 1 || len(charts[0].Smoke) != 0 || len(charts[0].Series) != 1 {
		t.Fatalf("missing ping samples should use the existing chart: %#v", charts)
	}
}
