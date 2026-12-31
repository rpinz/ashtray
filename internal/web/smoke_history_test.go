package web

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSmokeHistoryChartAndHandler(t *testing.T) {
	nan := math.NaN()
	points := []SmokeHistoryPoint{
		{Loss: .4, Median: 4, Pings: []float64{nan, 2, 4, 9, nan}},
		{Loss: nan, Median: nan, Pings: []float64{nan, nan, nan, nan, nan}},
	}

	columns, ok := smokeHistoryChart(points)
	if !ok || len(columns) != 2 || len(columns[0].Layers) != 1 ||
		columns[0].Layers[0] != (smokeLayer{Low: "71.11", High: "5.00"}) ||
		columns[0].Median != "52.22" || columns[0].LossHeight != "3.20" ||
		columns[1].HasMedian || columns[1].HasLoss || len(columns[1].Layers) != 0 {
		t.Fatalf("unexpected smoke history chart: %#v", columns)
	}
	if _, ok := smokeHistoryChart([]SmokeHistoryPoint{{Loss: 2, Pings: []float64{1}}}); ok {
		t.Fatal("accepted invalid loss")
	}
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(_ context.Context, source, host, span string, _ int64, row map[string]any) (SmokeHistorySeries, error) {
		if source != "p" || host != "h" || span != "-1d" || row["host"] != "h" {
			t.Errorf("unexpected request: %s %s %s %#v", source, host, span, row)
		}
		return SmokeHistorySeries{From: 90, Until: 110, Step: 10, Points: points}, nil
	})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{
		{"host": "h", "cnt": 5, "data": []float64{2, 4, 9}, "min": 2.0, "max": 9.0, "avg": 5.0, "loss": .4},
	}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h&range=1d", nil))
	body := r.Body.String()
	if r.Code != http.StatusOK || !strings.Contains(body, "History: h</h2>") ||
		strings.Count(body, `class="smoke-layer"`) != 1 || strings.Count(body, `class="smoke-loss"`) != 1 ||
		!strings.Contains(body, "range=7d") {
		t.Fatalf("unexpected response: %d %s", r.Code, body)
	}
	assertGraphGrids(t, body)
	for _, path := range []string{"/smoke-history?source=p&host=unknown", "/smoke-history?source=other&host=h"} {
		r = httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
		if r.Code != http.StatusNotFound {
			t.Fatalf("%s returned %d", path, r.Code)
		}
	}
}

func TestRemoteSmokeHistoryWithoutLiveSamples(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "p~agent1", LocalSource: "p", Host: "h", Sender: "agent1", History: true}})
	d.ConfigureTargetTree([]TargetNode{{Source: "p", Group: "targets", Label: "target"}})
	d.ConfigureSmokeHistory(map[string]bool{"p~agent1": true}, func(_ context.Context, source, host, span string, _ int64, row map[string]any) (SmokeHistorySeries, error) {
		if source != "p~agent1" || host != "h" || span != "-1h" || row["host"] != "h" {
			t.Errorf("unexpected request: %s %s %s %#v", source, host, span, row)
		}

		return SmokeHistorySeries{From: 90, Until: 110, Step: 10, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/smoke-history?source=p~agent1&host=h", http.StatusOK},
		{"/smoke-history?source=p~agent1&host=other", http.StatusNotFound},
		{"/smoke-history?source=p~other&host=h", http.StatusNotFound},
	} {
		r := httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if r.Code != tc.want {
			t.Fatalf("%s returned %d, want %d", tc.path, r.Code, tc.want)
		}
		if tc.want == http.StatusOK && !strings.Contains(r.Body.String(), "History: h / agent1") {
			t.Fatalf("missing sender label: %s", r.Body)
		}
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/navigation", nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "agent1 history") ||
		!strings.Contains(r.Body.String(), "source=p~agent1&amp;host=h") ||
		!strings.Contains(r.Body.String(), `hx-swap="innerHTML show:top"`) {
		t.Fatalf("remote history link unavailable without live samples: %d %s", r.Code, r.Body)
	}
}

func TestSmokeHistoryLinksWorkWithoutJavaScript(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	d.ConfigureTargetTree([]TargetNode{{Source: "p", Group: "targets", Label: "target"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 1, Until: 2, Step: 1, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	d.ConfigureLayout(&Layout{Rows: []LayoutRow{{Columns: []LayoutColumn{{Kind: "smoke", Width: 12}}}}})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{
		{"host": "h", "cnt": 1, "data": []float64{1}, "min": 1.0, "max": 1.0, "avg": 1.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/group?source=p&group=targets"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `aria-label="History for target" href="/smoke-history?source=p&amp;host=h" hx-get="/smoke-history?source=p&amp;host=h" hx-target="#history" hx-swap="innerHTML show:top">History</a>`) {
			t.Errorf("%s missing usable history link: %d %s", path, response.Code, response.Body)
		}
		if strings.HasPrefix(path, "/group") && !strings.Contains(response.Body.String(), `show:top">History: smoke</a>`) {
			t.Errorf("%s missing group smoke link: %s", path, response.Body)
		}
	}
}
