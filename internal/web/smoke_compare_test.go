package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestSmokeComparisonLoadsRangesIndividually(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistoryPresentation([]SmokeHistoryRange{
		{Label: "Short <window>", Range: "3h"},
		{Label: "Long window", Range: "400d"},
		{Label: "Same duration", Range: "3h"},
	}, 600, 200)
	d.ConfigureSmokeUnisonTolerance(2.5)
	var requests []string
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(_ context.Context, _, _, span string, _ int64, _ map[string]any) (SmokeHistorySeries, error) {
		requests = append(requests, span)
		return SmokeHistorySeries{From: 1, Until: 2, Step: 1, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	query := url.Values{"source": {"p"}, "host": {"h"}, "range": {"400d"}, "compare": {"1"}}
	request := httptest.NewRequest(http.MethodGet, "/smoke-history?"+query.Encode(), nil)
	request.Header.Set("HX-Request", "true")
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, request)
	body := response.Body.String()
	for _, expected := range []string{"Compare history: h", "Short &lt;window&gt;", "Same duration", "range=400d", "embedded=1&amp;index=2", `hx-trigger="intersect once"`, "Single range", `data-unison-tolerance="2.5"`, "Outliers retain independent scales"} {
		if !strings.Contains(body, expected) {
			t.Errorf("missing %q in %s", expected, body)
		}
	}
	if response.Code != http.StatusOK || len(requests) != 0 || strings.Contains(body, "<!doctype") || response.Header().Get("Vary") != "HX-Request" {
		t.Fatalf("comparison should render a fragment without fetching: %d %#v %s", response.Code, requests, body)
	}
	request = httptest.NewRequest(http.MethodGet, "/smoke-history?"+query.Encode(), nil)
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "<!doctype html>") || !strings.Contains(response.Body.String(), "/static/dashboard.js") {
		t.Fatalf("comparison fallback: %d %s", response.Code, response.Body)
	}
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h&range=3h&embedded=1&index=2", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "<h3>Same duration</h3>") ||
		strings.Contains(response.Body.String(), "Compare ranges") || len(requests) != 1 || requests[0] != "-3h" {
		t.Fatalf("embedded chart: %d %#v %s", response.Code, requests, response.Body)
	}
	for _, path := range []string{
		"/smoke-history?source=p&host=h&compare=1&embedded=1",
		"/smoke-history?source=p&host=h&embedded=1&index=1&range=3h",
		"/smoke-history?source=p&host=h&embedded=1&index=-1",
		"/smoke-history?source=p&host=h&compare=bad",
	} {
		response = httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusBadRequest {
			t.Errorf("%s returned %d", path, response.Code)
		}
	}
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=unknown&compare=1", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("unauthorized comparison: %d", response.Code)
	}
}

func TestSmokeComparisonFetchErrorRemainsAnError(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{}, errors.New("rrd failed")
	})
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h&range=1h&embedded=1&index=0", nil))
	if response.Code != http.StatusBadGateway {
		t.Fatalf("fetch failure returned %d: %s", response.Code, response.Body)
	}
}

func TestSmokeComparisonHiddenForSingleRange(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistoryPresentation([]SmokeHistoryRange{{Label: "Hourly", Range: "1h"}}, 600, 200)
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 1, Until: 2, Step: 1, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h", nil))
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "Compare ranges") {
		t.Fatalf("single range has comparison control: %d %s", response.Code, response.Body)
	}
}
