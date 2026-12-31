package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLegacyGraphRegistry(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "g", Field: "avg", GraphName: "default"}})
	graphs := map[string]GroupPlot{
		"alternate": {GraphName: "alternate", Field: "min", Presentation: &GraphPresentation{FormatY: ".2f bps"}},
		"bad":       {GraphName: "bad", LegacyUnsupported: true},
		"route":     {GraphName: "route", Kind: "mtr"},
		"stack":     {GraphName: "stack", Kind: "smokestack"},
	}
	d.ConfigureLegacyGraphs(graphs)
	graphs["alternate"].Presentation.FormatY = "ms"
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 10, Data: []map[string]any{
		{"host": "h", "cnt": 1, "data": []float64{2}, "min": 1.0, "max": 3.0, "avg": 2.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/graph?source=p.g&targets=all&config=stack&type=smokestack",
		"/legacy-graph-view?source=p.g&targets=all&config=stack&type=smokestack",
	} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK || (strings.HasPrefix(path, "/legacy") &&
			!strings.Contains(response.Body.String(), "legacy-smokestack-layer")) {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body)
		}
	}
	for _, path := range []string{
		"/graph?source=p.g&targets=all&config=alternate&type=multitarget",
		"/legacy-graph-view?source=p.g&targets=all&config=alternate&type=multitarget",
	} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK || (strings.HasPrefix(path, "/legacy") &&
			(!strings.Contains(response.Body.String(), "1.00bps") || strings.Contains(response.Body.String(), "2.00bps"))) {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body)
		}
	}
	for _, config := range []string{"bad", "route", "missing"} {
		for _, path := range []string{"/graph", "/legacy-graph-view"} {
			response := httptest.NewRecorder()
			d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path+"?source=p.g&targets=all&config="+config, nil))
			if response.Code != http.StatusNotImplemented {
				t.Errorf("%s %s: %d %s", path, config, response.Code, response.Body)
			}
		}
	}
}
