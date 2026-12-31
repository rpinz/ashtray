package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNativeGraphCaptions(t *testing.T) {
	previous := time.Local
	time.Local = time.FixedZone("test-local", 9*60*60)
	t.Cleanup(func() { time.Local = previous })
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "g", Field: "median"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeCaptionFormats("overview %% <now>", "<detail> %F %H:%M")
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 1, Until: 3, Step: 1, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	anchor := int64(1704067200)
	for _, tc := range []struct{ path, want string }{
		{"/fragments/smoke-overview?source=p&group=g", "Graph time: overview % &lt;now&gt; (UTC)"},
		{"/smoke-history?source=p&host=h&range=1h&until=" + strconv.FormatInt(anchor, 10), "Graph time: &lt;detail&gt; " + time.Unix(anchor, 0).UTC().Format("2006-01-02 15:04") + " (UTC)"},
	} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), tc.want) {
			t.Errorf("%s: status=%d missing %q: %s", tc.path, response.Code, tc.want, response.Body)
		}
	}
	d.ConfigureSmokeCaptionFormats("%n", "%n")
	for _, path := range []string{"/fragments/smoke-overview?source=p&group=g", "/smoke-history?source=p&host=h&range=1h"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusInternalServerError {
			t.Errorf("%s: accepted invalid configured caption: %d", path, response.Code)
		}
	}
}
