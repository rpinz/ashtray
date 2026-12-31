package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNativeSmokeHistoryWithoutLiveSamples(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargetTree([]TargetNode{
		{Source: "p", Group: "targets", Label: "target"},
		{Source: "hidden", Group: "targets", Label: "secret", Hidden: true},
	})
	hosts := map[string]string{"p": "h", "hidden": "private"}
	d.ConfigureSmokeHistoryHosts(hosts)
	hosts["p"] = "mutated"
	d.ConfigureSmokeHistory(map[string]bool{"p": true, "hidden": true}, func(_ context.Context, source, host, span string, _ int64, row map[string]any) (SmokeHistorySeries, error) {
		if source != "p" || host != "h" || span != "-1h" || row["host"] != "h" {
			t.Errorf("unexpected request: %s %s %s %#v", source, host, span, row)
		}
		return SmokeHistorySeries{From: 90, Until: 110, Step: 10, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/smoke-history?source=p&host=h", http.StatusOK},
		{"/smoke-history?source=p&host=other", http.StatusNotFound},
		{"/smoke-history?source=other&host=h", http.StatusNotFound},
	} {
		r := httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if r.Code != tc.want {
			t.Fatalf("%s returned %d, want %d", tc.path, r.Code, tc.want)
		}
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/navigation", nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `source=p&amp;host=h`) ||
		strings.Contains(r.Body.String(), "secret") {
		t.Fatalf("native history link unavailable or hidden target visible: %d %s", r.Code, r.Body)
	}
}
