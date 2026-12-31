package web

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSmokeHistoryZoom(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	var gotSpan string
	var gotEnd int64
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(_ context.Context, _, _, span string, end int64, _ map[string]any) (SmokeHistorySeries, error) {
		gotSpan, gotEnd = span, end
		return SmokeHistorySeries{From: 1, Until: 2, Step: 1, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	end := time.Now().Unix() - 7200
	path := "/smoke-history?source=p&host=h&range=1h&until=" + strconv.FormatInt(end, 10)
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	pattern := regexp.MustCompile(`href="([^"]+)"[^>]*>Zoom in</a>`)
	match := pattern.FindStringSubmatch(response.Body.String())
	if len(match) != 2 {
		t.Fatalf("missing zoom control: %s", response.Body)
	}
	zoomPath := html.UnescapeString(match[1])
	parsed, err := url.Parse(zoomPath)
	if err != nil || parsed.Query().Get("zoom") != "1800" || parsed.Query().Get("until") != strconv.FormatInt(end-900, 10) {
		t.Fatalf("unexpected zoom URL %q: %v", zoomPath, err)
	}
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, zoomPath, nil))
	if response.Code != http.StatusOK || gotSpan != "-1800s" || gotEnd != end-900 ||
		!strings.Contains(response.Body.String(), "Zoom window: 1800 seconds") ||
		!strings.Contains(response.Body.String(), "zoom=1800") || !strings.Contains(response.Body.String(), "Zoom out") {
		t.Fatalf("zoom response: %d %q %d %s", response.Code, gotSpan, gotEnd, response.Body)
	}
	for _, invalid := range []string{"0", "-1", "315360001", "invalid"} {
		response = httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path+"&zoom="+invalid, nil))
		if response.Code != http.StatusBadRequest {
			t.Errorf("zoom %q accepted: %d", invalid, response.Code)
		}
	}
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path+"&zoom=1800&compare=1", nil))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("comparison unexpectedly accepted custom zoom: %d", response.Code)
	}
}
