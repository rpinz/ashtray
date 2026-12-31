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

func TestSmokeMultihostValidationAndRendering(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"local": "h"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "remote", LocalSource: "local", Host: "h", Sender: "edge", History: true}})
	var ends []int64
	d.ConfigureSmokeHistory(map[string]bool{"local": true, "remote": true}, func(_ context.Context, source, host, span string, end int64, row map[string]any) (SmokeHistorySeries, error) {
		if host != "h" || span != "-1h" || row["host"] != "h" {
			t.Errorf("unexpected fetch: %s %s %s %#v", source, host, span, row)
		}
		ends = append(ends, end)
		nan := math.NaN()
		if source == "local" {
			return SmokeHistorySeries{From: 0, Until: 40, Step: 10, Points: []SmokeHistoryPoint{
				{Loss: 0, Median: 0, Pings: []float64{0}},
				{Loss: 1, Median: nan, Pings: []float64{nan}},
				{Loss: 0, Median: 4, Pings: []float64{4}},
				{Loss: 0, Median: 6, Pings: []float64{6}},
			}}, nil
		}
		return SmokeHistorySeries{From: 0, Until: 40, Step: 20, Points: []SmokeHistoryPoint{
			{Loss: 0, Median: 2, Pings: []float64{2}},
			{Loss: 0, Median: 8, Pings: []float64{8}},
		}}, nil
	})
	comparison := SmokeComparisonTarget{Source: "compare", Group: "targets", Label: "<Multi>",
		Members: []SmokeComparisonMember{{Source: "local", Host: "h", Label: "Local"}, {Source: "remote", Host: "h"}}}
	if err := d.ConfigureSmokeComparisons([]SmokeComparisonTarget{comparison}); err != nil {
		t.Fatal(err)
	}
	comparison.Members[0].Label = "mutated"
	palette := [][3]byte{{0x12, 0xab, 0xef}, {0xf0, 0xe1, 0xd2}}
	d.ConfigureSmokeMultihostColors(palette)
	palette[0][0] = 0xff
	if err := d.ConfigureSmokeComparisons([]SmokeComparisonTarget{{Source: "bad", Group: "targets", Members: []SmokeComparisonMember{{Source: "remote", Host: "wrong"}}}}); err == nil {
		t.Fatal("unknown sender target accepted")
	}
	d.ConfigureTargetTree([]TargetNode{
		{Source: "compare", Group: "targets", Label: "Multi"},
		{HierarchyHeader: true, Hierarchy: "other", Label: "Other"},
		{Source: "compare", Group: "targets", Label: "Multi", Hierarchy: "other", Alternate: true},
	})
	for _, path := range []string{"/group?source=compare&group=targets&hierarchy=other", "/smoke-multihost?source=compare&group=targets&hierarchy=other"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `&amp;hierarchy=other`) {
			t.Fatalf("%s lost hierarchy: %d %s", path, response.Code, response.Body)
		}
	}
	ends = nil
	for _, path := range []string{"/", "/group?source=compare&group=targets", "/fragments/group?source=compare&group=targets"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Open comparison") || !strings.Contains(response.Body.String(), "&lt;Multi&gt;") {
			t.Errorf("%s: %d %s", path, response.Code, response.Body)
		}
	}
	request := httptest.NewRequest(http.MethodGet, "/smoke-multihost?source=compare&group=targets&range=1h&until=1700000000", nil)
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, request)
	body := response.Body.String()
	for _, want := range []string{"<!doctype html>", "Local", "h / edge", "History and packet loss",
		`points="200.00,50.00 300.00,27.50"`, `points="100.00,72.50 300.00,5.00"`,
		`cx="0.00" cy="95.00"`, `--target-color: #12abef`, `--target-color: #f0e1d2`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q: %s", want, body)
		}
	}
	if response.Code != http.StatusOK || len(ends) != 2 || ends[0] != 1700000000 || ends[1] != 1700000000 || strings.Contains(body, "mutated") {
		t.Fatalf("invalid comparison: %d ends=%v %s", response.Code, ends, body)
	}
	d.ConfigureSmokeMultihostColors([][3]byte{{0x12, 0xab, 0xef}})
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-multihost?source=compare&group=targets&range=1h&overview=1", nil))
	if response.Code != http.StatusOK || strings.Count(response.Body.String(), `--target-color: #12abef`) != 2 {
		t.Fatalf("palette did not cycle on overview: %d %s", response.Code, response.Body)
	}
	d.ConfigureSmokeMultihostColors(nil)
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-multihost?source=compare&group=targets&range=1h", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `--target-color: #2aa198`) {
		t.Fatalf("default palette was not restored: %d %s", response.Code, response.Body)
	}
}

func TestSmokeMultihostPartialFailureAndErrors(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"one": "h", "two": "h"})
	d.ConfigureSmokeHistory(map[string]bool{"one": true, "two": true}, func(_ context.Context, source, _, _ string, _ int64, _ map[string]any) (SmokeHistorySeries, error) {
		if source == "two" {
			return SmokeHistorySeries{}, errors.New("private backend error")
		}

		return SmokeHistorySeries{From: 0, Until: 1, Step: 1, Points: []SmokeHistoryPoint{{Loss: 1, Median: math.NaN(), Pings: []float64{math.NaN()}}}}, nil
	})
	target := SmokeComparisonTarget{Source: "c", Group: "g", Members: []SmokeComparisonMember{{Source: "one", Host: "h"}, {Source: "two", Host: "h"}}}
	if err := d.ConfigureSmokeComparisons([]SmokeComparisonTarget{target}); err != nil {
		t.Fatal(err)
	}
	duplicate := target
	duplicate.Members = []SmokeComparisonMember{{Source: "one", Host: "h"}, {Source: "one", Host: "h"}}
	if err := d.ConfigureSmokeComparisons([]SmokeComparisonTarget{duplicate}); err == nil {
		t.Fatal("duplicate reference accepted")
	}
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/smoke-multihost?source=c&group=g", http.StatusOK},
		{"GET", "/smoke-multihost?source=c&group=other", http.StatusNotFound},
		{"GET", "/smoke-multihost?source=c&group=g&range=bad", http.StatusBadRequest},
		{"GET", "/smoke-multihost?source=c&group=g&until=-1", http.StatusBadRequest},
		{"POST", "/smoke-multihost?source=c&group=g", http.StatusMethodNotAllowed},
	} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(tc.method, tc.path, nil)
		request.Header.Set("HX-Request", "true")
		d.Handler().ServeHTTP(response, request)
		if response.Code != tc.status {
			t.Errorf("%s: %d %s", tc.path, response.Code, response.Body)
		}
		if tc.status == http.StatusOK && (!strings.Contains(response.Body.String(), "History unavailable.") ||
			!strings.Contains(response.Body.String(), "No median samples available") || strings.Contains(response.Body.String(), "private backend error") ||
			strings.Contains(response.Body.String(), "<!doctype")) {
			t.Fatalf("unexpected partial failure: %s", response.Body)
		}
	}
}

func TestSmokeMultihostOverviewUsesOverviewRange(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeOverviewPresentation("6h", 500, 100)
	d.ConfigureSmokeHistoryPresentation([]SmokeHistoryRange{{Label: "Day", Range: "1d"}}, 600, 200)
	var span string
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(_ context.Context, _, _, from string, _ int64, _ map[string]any) (SmokeHistorySeries, error) {
		span = from
		return SmokeHistorySeries{From: 0, Until: 1, Step: 1, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	if err := d.ConfigureSmokeComparisons([]SmokeComparisonTarget{{Source: "c", Group: "g", Members: []SmokeComparisonMember{{Source: "p", Host: "h"}}}}); err != nil {
		t.Fatal(err)
	}

	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-multihost?source=c&group=g&overview=1", nil))
	if response.Code != http.StatusOK || span != "-6h" || !strings.Contains(response.Body.String(), "host=h&amp;range=1d") ||
		!strings.Contains(response.Body.String(), `minmax(0, 500px)`) || !strings.Contains(response.Body.String(), `height: 100px`) {
		t.Fatalf("overview range or detail fallback: %d %q %s", response.Code, span, response.Body)
	}
}

func TestSmokeHistoryFetchersAreScopedToTheirViews(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistoryPresentation([]SmokeHistoryRange{{Label: "Hour", Range: "1h"}}, 600, 200)
	d.ConfigureSmokeOverviewPresentation("1h", 500, 100)
	var used []string
	series := SmokeHistorySeries{From: 0, Until: 2, Step: 1, Points: []SmokeHistoryPoint{
		{Loss: 0, Median: 1, Pings: []float64{1}}, {Loss: 0, Median: 2, Pings: []float64{2}},
	}}
	base := func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		used = append(used, "base")
		return series, nil
	}
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, base)
	d.ConfigureSmokeDetailHistory(func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		used = append(used, "detail")
		return series, nil
	})
	d.ConfigureSmokePlotHistory(func(_ context.Context, _, _, _ string, _ int64, _ map[string]any, width int) (SmokeHistorySeries, error) {
		if width != 600 {
			t.Errorf("comparison width = %d", width)
		}
		used = append(used, "plot")
		return series, nil
	})
	d.ConfigureSmokeOverviewHistory(func(_ context.Context, _, _, _ string, _ int64, _ map[string]any, width int) (SmokeHistorySeries, error) {
		if width != 500 {
			t.Errorf("overview width = %d", width)
		}
		used = append(used, "overview")
		return series, nil
	})
	if err := d.ConfigureSmokeComparisons([]SmokeComparisonTarget{{Source: "c", Group: "g", Members: []SmokeComparisonMember{{Source: "p", Host: "h"}}}}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/smoke-history?source=p&host=h",
		"/smoke-multihost?source=c&group=g",
		"/smoke-multihost?source=c&group=g&overview=1",
	} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body)
		}
	}
	d.ConfigureSmokeOverviewPresentation("1h", 0, 0)
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-multihost?source=c&group=g&overview=1", nil))
	if response.Code != http.StatusOK || strings.Join(used, ",") != "detail,plot,overview,base" {
		t.Fatalf("incorrect fetch routing: %d %v", response.Code, used)
	}
}
