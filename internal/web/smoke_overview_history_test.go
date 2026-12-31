package web

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNativeOverviewHistoryBeforeAndAfterSamples(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "h", Groups: []string{"targets"}},
		{Source: "p~edge", Host: "h", Groups: []string{"targets"}},
		{Source: "secret", Host: "hidden", Groups: []string{"targets"}},
	})
	d.ConfigureGroupPlots([]GroupPlot{
		{Source: "p", Name: "targets", Field: "median", DisplayName: "Public"},
		{Source: "p~edge", Name: "targets", Field: "median", DisplayName: "Public [Edge]", DisableInspect: true},
		{Source: "secret", Name: "targets", Field: "median", DisplayName: "Private"},
	})
	d.ConfigureTargetTree([]TargetNode{{Source: "p", Group: "targets"}, {Source: "secret", Group: "targets", Hidden: true}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h", "secret": "hidden"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "p~edge", LocalSource: "p", Host: "h", Sender: "Edge", History: true}})
	nan := math.NaN()
	calls := 0
	d.ConfigureSmokeHistory(map[string]bool{"p": true, "p~edge": true, "secret": true}, func(_ context.Context, source, host, span string, _ int64, row map[string]any) (SmokeHistorySeries, error) {
		calls++
		if host != "h" || span != "-1h" || row["host"] != "h" || (source != "p" && source != "p~edge") {
			t.Errorf("unexpected history request: %s %s %s %#v", source, host, span, row)
		}

		return SmokeHistorySeries{From: 10, Until: 40, Step: 10, Points: []SmokeHistoryPoint{
			{Loss: 0, Median: 2, Pings: []float64{1, 2, 4}},
			{Loss: nan, Median: nan, Pings: []float64{nan, nan, nan}},
			{Loss: 1, Median: nan, Pings: []float64{nan, nan, nan}},
		}}, nil
	})
	for _, path := range []string{"/", "/fragments/targets"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		body := response.Body.String()
		for _, want := range []string{"Public", "Public [Edge]", `hx-preserve`, `hx-trigger="load, every 30s"`, `source=p~edge`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q", path, want)
			}
		}
		if strings.Contains(body, "Private") || calls != 0 {
			t.Fatalf("overview exposed hidden target or blocked on history: %d %s", calls, body)
		}
		if strings.Contains(body, `<h2><a href="/group?source=p~edge&amp;group=targets"`) {
			t.Fatalf("disabled inspect link appeared before the first sample: %s", body)
		}
	}
	for _, source := range []string{"p", "p~edge"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source="+source+"&group=targets", nil))
		body := response.Body.String()
		for _, want := range []string{"RRD history", "Historical smoke latency distribution", "Scale: 0.00ms", `class="smoke-layer"`, `height="8.00"`, `class="overview-history-link"`, `host=h`,
			"Fetched AVERAGE interval statistics", "<td>2.00 ms</td>", "<td>50.0%</td>", "<td>1 / 3</td>", "<td>2 / 3</td>"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q: %s", source, want, body)
			}
		}
		if response.Code != http.StatusOK || strings.Contains(body, `class="history-median-line"`) {
			t.Fatalf("%s: unexpected response or median line across gap: %d %s", source, response.Code, body)
		}
		assertGraphGrids(t, body)
	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source=p&group=targets&hierarchy=other", nil))
	if !strings.Contains(response.Body.String(), `host=h&amp;hierarchy=other`) {
		t.Fatalf("history graph lost hierarchy: %s", response.Body)
	}
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 42, Data: []map[string]any{
		{"host": "h", "cnt": 1, "data": []float64{20}, "min": 20.0, "max": 20.0, "avg": 20.0, "median": 20.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source=p&group=targets", nil))
	if !strings.Contains(response.Body.String(), "Historical smoke latency distribution") || strings.Contains(response.Body.String(), "20.00ms") {
		t.Fatalf("new sample replaced RRD history: %s", response.Body)
	}
}

func TestNativeOverviewHistoryFailureAndEligibility(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{}, errors.New("missing RRD")
	})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{
		{"host": "h", "cnt": 3, "data": []float64{1, 2, 3}, "min": 1.0, "max": 3.0, "avg": 2.0, "median": 2.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}

	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source=p&group=targets", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "RRD history unavailable; showing live samples.") ||
		!strings.Contains(response.Body.String(), `class="smoke-layer"`) {
		t.Fatalf("missing fallback: %d %s", response.Code, response.Body)
	}
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 1, Until: 2, Step: 1, Points: []SmokeHistoryPoint{{Loss: 2, Median: 1, Pings: []float64{1}}}}, nil
	})
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source=p&group=targets", nil))
	if !strings.Contains(response.Body.String(), "RRD history unavailable; showing live samples.") || !strings.Contains(response.Body.String(), `class="smoke-layer"`) {
		t.Fatalf("invalid history should preserve the live chart: %s", response.Body)
	}
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		nan := math.NaN()
		return SmokeHistorySeries{From: 1, Until: 2, Step: 1, Points: []SmokeHistoryPoint{{Loss: nan, Median: nan, Pings: []float64{nan}}}}, nil
	})
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source=p&group=targets", nil))
	if !strings.Contains(response.Body.String(), "No latency samples in this interval.") || strings.Contains(response.Body.String(), `class="smoke-median"`) {
		t.Fatalf("unknown history should not fabricate data: %s", response.Body)
	}
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/fragments/smoke-overview?source=p&group=targets", http.StatusMethodNotAllowed},
		{http.MethodGet, "/fragments/smoke-overview?source=p&group=other", http.StatusNotFound},
		{http.MethodGet, "/fragments/smoke-overview?source=other&group=targets", http.StatusNotFound},
	} {
		response = httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(tc.method, tc.path, nil))
		if response.Code != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, response.Code, tc.want)
		}
	}
	d.ConfigureTargets([]Target{{Source: "p", Host: "other", Groups: []string{"targets"}}})
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source=p&group=targets", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("multi-target group must not use a single RRD: %d", response.Code)
	}
}

func TestNativeOverviewDistinguishesUnknownLoss(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		nan := math.NaN()
		return SmokeHistorySeries{From: 0, Until: 3, Step: 1, Points: []SmokeHistoryPoint{
			{Loss: 0, Median: 0, Pings: []float64{0}},
			{Loss: nan, Median: nan, Pings: []float64{nan}},
			{Loss: 1, Median: nan, Pings: []float64{nan}},
		}}, nil
	})
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source=p&group=targets", nil))
	body := response.Body.String()
	for _, want := range []string{
		`class="history-loss-missing" x="75.000000" y="92" width="150.000000" height="8"`,
		`class="smoke-loss" x="298.00" y="92" width="2" height="8.00"`, "unknown loss",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q: %s", want, body)
		}
	}
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", response.Code, body)
	}
}
