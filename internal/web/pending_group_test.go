package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestNativeGroupBeforeLiveSamples(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureLayout(&Layout{IndexColumns: 1, IndexRows: 1, Rows: []LayoutRow{{Columns: []LayoutColumn{{Width: 12, Kind: "smoke"}}}}})
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "h", Groups: []string{"targets"}},
		{Source: "p~edge", Host: "h", Groups: []string{"targets"}},
	})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", DisplayName: "Public target"},
		{Source: "p~edge", Name: "targets", DisplayName: "Public target [Edge]"}})
	d.ConfigureTargetTree([]TargetNode{{Source: "p", Group: "targets", Label: "Public target"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "p~edge", LocalSource: "p", Host: "h", Sender: "Edge", History: true}})
	d.ConfigureSmokeHistory(map[string]bool{"p": true, "p~edge": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 1, Until: 2, Step: 1, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	for _, tc := range []struct {
		source string
		want   []string
	}{
		{"p", []string{"No live samples yet", "Public target", "Open RRD history", "Edge live", "Edge history"}},
		{"p~edge", []string{"No live samples yet", "Public target [Edge]", "Open RRD history", `source=p~edge&amp;host=h`}},
	} {
		q := url.Values{"source": {tc.source}, "group": {"targets"}}
		for _, path := range []string{"/group?", "/fragments/group?"} {
			response := httptest.NewRecorder()
			d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path+q.Encode(), nil))
			if response.Code != http.StatusOK {
				t.Fatalf("%s %s: %d %s", path, tc.source, response.Code, response.Body)
			}
			for _, text := range tc.want {
				if !strings.Contains(response.Body.String(), text) {
					t.Errorf("%s %s missing %q in %s", path, tc.source, text, response.Body)
				}
			}
			if strings.Contains(response.Body.String(), "0.0% loss") {
				t.Fatalf("no sample should not fabricate loss: %s", response.Body)
			}
		}
	}
	for _, raw := range []string{
		"/group?source=other&group=targets",
		"/group?source=p&group=other",
		"/group?source=p~other&group=targets",
	} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, raw, nil))
		if response.Code != http.StatusNotFound {
			t.Errorf("%s returned %d", raw, response.Code)
		}
	}
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{
		{"host": "h", "cnt": 3, "data": []float64{1, 2, 3}, "min": 1.0, "max": 3.0, "avg": 2.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/group?source=p&group=targets", nil))
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "No live samples yet") ||
		!strings.Contains(response.Body.String(), "Smoke latency distribution") {
		t.Fatalf("group did not switch to live data: %d %s", response.Code, response.Body)
	}
}

func TestPendingGroupWithoutLocalHistory(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureLayout(&Layout{})
	d.ConfigureTargetTree([]TargetNode{{Source: "p", Group: "targets", Label: "Target"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "p~edge", LocalSource: "p", Host: "h", Sender: "Edge"}})
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/group?source=p&group=targets", nil))
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "Open RRD history") ||
		!strings.Contains(response.Body.String(), "Edge live") || strings.Contains(response.Body.String(), "Edge history") {
		t.Fatalf("unavailable history should not be linked: %d %s", response.Code, response.Body)
	}
}
