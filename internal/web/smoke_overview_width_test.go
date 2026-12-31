package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSmokeOverviewUsesWidthFetcher(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "p~edge", LocalSource: "p", Host: "h", Sender: "edge", History: true}})
	d.ConfigureSmokeOverviewPresentation("1h", 33, 80)
	var normal, overview int
	series := SmokeHistorySeries{From: 0, Until: 2, Step: 1, Points: []SmokeHistoryPoint{
		{Median: 1, Loss: 0, Pings: []float64{1}}, {Median: 2, Loss: 0, Pings: []float64{2}},
	}, GraphStats: &SmokeGraphStatistics{MedianAverage: 5, ReplyDeviationAverage: 2}}
	d.ConfigureSmokeHistory(map[string]bool{"p": true, "p~edge": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		normal++
		return series, nil
	})
	d.ConfigureSmokeOverviewHistory(func(_ context.Context, _, _, _ string, _ int64, _ map[string]any, width int) (SmokeHistorySeries, error) {
		if width != 33 {
			return SmokeHistorySeries{}, errors.New("wrong graph width")
		}
		overview++
		return series, nil
	})
	if err := d.ConfigureSmokeComparisons([]SmokeComparisonTarget{{Source: "c", Group: "g", Members: []SmokeComparisonMember{
		{Source: "p", Host: "h"}, {Source: "p~edge", Host: "h"},
	}}}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/fragments/smoke-overview?source=p&group=targets",
		"/smoke-multihost?source=c&group=g&overview=1",
		"/smoke-multihost?source=c&group=g",
	} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body)
		}
		if strings.Contains(path, "overview") && (!strings.Contains(response.Body.String(), "2.00 ms") ||
			!strings.Contains(response.Body.String(), "2.50")) {
			t.Fatalf("%s: graph statistics missing: %s", path, response.Body)
		}
	}
	if overview != 3 || normal != 2 {
		t.Fatalf("unexpected fetch paths: overview=%d detail=%d", overview, normal)
	}
}
