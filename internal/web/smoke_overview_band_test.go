package web

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSmokeOverviewDeviationBands(t *testing.T) {
	nan := math.NaN()
	points := []SmokeHistoryPoint{
		{Median: 3, Loss: 0, Pings: []float64{1, 3, 5}},
		{Median: 4, Loss: 1.0 / 3, Pings: []float64{nan, 4, 8}},
		{Median: nan, Loss: 1, Pings: []float64{nan, nan, nan}},
		{Median: 0, Loss: 0, Pings: []float64{0, 0, 0}},
		{Median: 6, Loss: 0, Pings: []float64{2, 6, 10}},
	}
	columns, scale, valid := smokeOverviewColumns(points)
	if !valid || math.Abs(scale-(6+math.Sqrt(32.0/3)/2)) > 1e-12 ||
		columns[2].HasMedian || len(columns[2].Layers) != 0 || !columns[2].HasLoss {
		t.Fatalf("invalid deviation columns: scale=%g columns=%+v", scale, columns)
	}
	bands := smokeOverviewBands(columns)
	if len(bands) != 2 || strings.Contains(bands[0], columns[3].X+",") ||
		strings.Contains(bands[1], columns[1].X+",") {
		t.Fatalf("bands connected across an unknown interval: %v", bands)
	}
	if got := overviewReplyDeviation([]float64{nan, 4, 8}); math.Abs(got-math.Sqrt(32.0/3)) > 1e-12 {
		t.Fatalf("partial loss deviation = %g", got)
	}
	for _, value := range []float64{overviewReplyDeviation([]float64{nan, nan, nan}), overviewReplyDeviation([]float64{0, 0, 0})} {
		if value != 0 {
			t.Fatalf("empty or zero replies produced deviation %g", value)
		}
	}
	limited, _, valid := smokeOverviewColumns(limitOverviewPoints(points, 0.003))
	if !valid || limited[1].HasMedian || len(limited[1].Layers) != 0 || !limited[1].HasLoss {
		t.Fatalf("limit did not mask band while retaining loss: %+v", limited[1])
	}
	large, _, valid := smokeOverviewColumns([]SmokeHistoryPoint{{Median: math.MaxFloat64, Loss: 0,
		Pings: []float64{0, math.MaxFloat64}}})
	if !valid || strings.Contains(large[0].Median, "Inf") || strings.Contains(large[0].Layers[0].High, "Inf") {
		t.Fatalf("large valid values produced invalid coordinates: %+v", large)
	}
}

func TestSmokeOverviewBandsHTTP(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "p~edge", LocalSource: "p", Host: "h", Sender: "edge", History: true}})
	d.ConfigureSmokeHistory(map[string]bool{"p": true, "p~edge": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 0, Until: 3, Step: 1, Points: []SmokeHistoryPoint{
			{Median: 3, Loss: 0, Pings: []float64{1, 3, 5}},
			{Median: 4, Loss: 1.0 / 3, Pings: []float64{math.NaN(), 4, 8}},
			{Median: 6, Loss: 0, Pings: []float64{2, 6, 10}},
		}}, nil
	})
	if err := d.ConfigureSmokeComparisons([]SmokeComparisonTarget{{Source: "c", Group: "g", Members: []SmokeComparisonMember{
		{Source: "p", Host: "h"}, {Source: "p~edge", Host: "h"},
	}}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, required string
		count          int
	}{
		{"/fragments/smoke-overview?source=p&group=targets", `class="smoke-overview-band"`, 1},
		{"/smoke-multihost?source=c&group=g&overview=1", `class="smoke-comparison-band"`, 2},
		{"/smoke-multihost?source=c&group=g", `class="smoke-comparison-band"`, 0},
	} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if response.Code != http.StatusOK || strings.Count(response.Body.String(), tc.required) != tc.count {
			t.Errorf("%s: wrong deviation bands: %d %s", tc.path, response.Code, response.Body)
		}
		if strings.Contains(tc.path, "smoke-overview") &&
			(!strings.Contains(response.Body.String(), "Average reply standard deviation") || !strings.Contains(response.Body.String(), "2.72 ms")) {
			t.Errorf("overview did not render reply deviation statistic: %s", response.Body)
		}
		if strings.Contains(tc.path, "overview=1") && strings.Count(response.Body.String(), "average reply deviation 2.72 ms") != 2 {
			t.Errorf("comparison did not retain both members' deviation statistics: %s", response.Body)
		}
	}
}
