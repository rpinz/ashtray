package web

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSmokeHistorySummaryPreservesGaps(t *testing.T) {
	nan := math.NaN()
	points := []SmokeHistoryPoint{
		{Loss: 0, Median: 1, Pings: []float64{1}},
		{Loss: 0, Median: 2, Pings: []float64{2}},
		{Loss: nan, Median: nan, Pings: []float64{nan}},
		{Loss: 0.5, Median: 4, Pings: []float64{4}},
		{Loss: 1, Median: 5, Pings: []float64{5}},
	}
	columns, ok := smokeHistoryChart(points)
	if !ok {
		t.Fatal("invalid fixture")
	}
	summary := summarizeSmokeHistory(points, columns)
	if !summary.HasLatency || summary.Maximum != "5.00" || summary.HalfMaximum != "2.50" ||
		summary.LatestMedian != "5.00 ms" || summary.LatestLoss != "100.0%" || len(summary.MedianLines) != 2 {
		t.Fatalf("unexpected summary: %#v", summary)
	}
	if summary.MedianLines[0] != columns[0].X+","+columns[0].Median+" "+columns[1].X+","+columns[1].Median ||
		summary.MedianLines[1] != columns[3].X+","+columns[3].Median+" "+columns[4].X+","+columns[4].Median {
		t.Fatalf("median line connects missing data: %#v", summary.MedianLines)
	}
	unknown := summarizeSmokeHistory([]SmokeHistoryPoint{{Loss: nan, Median: nan, Pings: []float64{nan}}}, nil)
	if unknown.HasLatency || unknown.LatestMedian != "—" || unknown.LatestLoss != "—" {
		t.Fatalf("unknown data was displayed as measured: %#v", unknown)
	}
}

func TestSmokeHistoryRangeNavigationAndEmptyState(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(_ context.Context, _, _, _ string, _ int64, _ map[string]any) (SmokeHistorySeries, error) {
		nan := math.NaN()
		return SmokeHistorySeries{From: 90, Until: 110, Step: 10, Points: []SmokeHistoryPoint{{Loss: 1, Median: nan, Pings: []float64{nan}}}}, nil
	})
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h&range=1d", nil))
	body := response.Body.String()
	for _, expected := range []string{
		`href="/smoke-history?source=p&amp;host=h&amp;range=1d"`,
		`aria-current="true">1d</a>`, "Final fetched interval packet loss", "100.0%", "No latency samples in this interval.",
		"Reply distribution", "Median latency", "Packet loss",
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("missing %q in %s", expected, body)
		}
	}
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", response.Code, body)
	}
}

func TestEmptySmokeHistoryStillHasGridlines(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 90, Until: 110, Step: 10}, nil
	})
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", response.Code, response.Body)
	}
	assertGraphGrids(t, response.Body.String())
}

func TestSmokeHistoryZeroUnknownAndSmallLatency(t *testing.T) {
	nan := math.NaN()
	points := []SmokeHistoryPoint{
		{Loss: 0, Median: 0, Pings: []float64{0}},
		{Loss: 1, Median: nan, Pings: []float64{nan}},
		{Loss: .000001, Median: .001, Pings: []float64{.001}},
		{Loss: nan, Median: nan, Pings: []float64{nan}},
	}
	columns, valid := smokeHistoryChart(points)
	if !valid {
		t.Fatal("invalid fixture")
	}
	summary := summarizeSmokeHistory(points, columns)
	if summary.LatestLoss != "—" || summary.LatestMedian != "—" || summary.Maximum != "0.001" {
		t.Fatalf("unexpected summary: %#v", summary)
	}
	latest := summarizeSmokeHistory(points[:3], columns[:3])
	if latest.LatestMedian != "0.001 ms" || latest.LatestLoss != "0.0001%" {
		t.Fatalf("small measurements rounded to zero: %#v", latest)
	}
	inspection, valid := inspectSmokeHistory(SmokeHistorySeries{From: 0, Until: 4, Step: 1, Points: points}, columns)
	if !valid || !strings.Contains(inspection[0].Description, "median 0.00 ms, loss 0.0%") ||
		!strings.Contains(inspection[1].Description, "median unknown, loss 100.0%") ||
		!strings.Contains(inspection[2].Description, "median 0.001 ms, loss 0.0001%") ||
		!strings.Contains(inspection[3].Description, "median unknown, loss unknown") {
		t.Fatalf("unexpected inspection: %#v", inspection)
	}
}
