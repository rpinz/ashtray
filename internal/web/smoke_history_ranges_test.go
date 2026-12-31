package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConfiguredSmokeHistoryRanges(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	ranges := []SmokeHistoryRange{{Label: "Last <3> hours", Range: "3h"}, {Label: "Last 400 days", Range: "400d"}}
	d.ConfigureSmokeHistoryPresentation(ranges, 600, 200)
	ranges[0].Range = "1s"
	var got string
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(_ context.Context, _, _, span string, _ int64, _ map[string]any) (SmokeHistorySeries, error) {
		got = span
		return SmokeHistorySeries{From: 1, Until: 2, Step: 1, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	for _, tc := range []struct {
		query, span string
		status      int
	}{
		{"", "-3h", http.StatusOK},
		{"&range=400d", "-400d", http.StatusOK},
		{"&range=1h", "", http.StatusBadRequest},
		{"&range=999999y", "", http.StatusBadRequest},
	} {
		got = ""
		r := httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h"+tc.query, nil))
		if r.Code != tc.status || got != tc.span {
			t.Fatalf("%q: status=%d span=%q body=%s", tc.query, r.Code, got, r.Body)
		}
		if tc.status == http.StatusOK {
			for _, text := range []string{"Last &lt;3&gt; hours", "range=400d", "grid-template-columns: max-content minmax(0, 600px)", "height: 200px"} {
				if !strings.Contains(r.Body.String(), text) {
					t.Errorf("missing %q in %s", text, r.Body)
				}
			}
		}
	}
}
