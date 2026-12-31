package web

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokeUptimeColorBoundaries(t *testing.T) {
	colors := smokeUptimeColors([]smokeping.DetailUptimeColor{
		{Threshold: 20, Color: [3]byte{0, 0, 255}, Label: "second"},
		{Threshold: 10, Color: [3]byte{255, 0, 0}, Label: "first"},
	})
	for _, tc := range []struct {
		value float64
		want  string
	}{
		{0, "#ff0000"}, {9.9, "#ff0000"}, {10, "#0000ff"}, {20, "#0000ff"},
		{20.1, ""}, {math.NaN(), ""}, {-1, ""},
	} {
		if got := smokeUptimeColorFor(colors, tc.value); got != tc.want {
			t.Errorf("uptime %g: got %q want %q", tc.value, got, tc.want)
		}
	}
	defaults := smokeUptimeColors(nil)
	if smokeUptimeColorFor(defaults, 3599) != "#ffd3d3" || smokeUptimeColorFor(defaults, 3600) != "#ffe4c7" ||
		smokeUptimeColorFor(defaults, 2592000) != "#daecff" {
		t.Fatal("incorrect default uptime thresholds")
	}
}

func TestNativeDetailUptimeBackground(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeUptimeColors([]smokeping.DetailUptimeColor{
		{Threshold: 10, Color: [3]byte{255, 0, 0}, Label: "<short>"},
		{Threshold: 20, Color: [3]byte{0, 0, 255}, Label: "long"},
	})
	available := true
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 1, Until: 5, Step: 1, UptimeAvailable: available, DetailStats: &SmokeDetailStatistics{UptimeLast: 129600}, Points: []SmokeHistoryPoint{
			{Uptime: 0, Loss: 0, Median: 1, Pings: []float64{1}},
			{Uptime: 10, Loss: 0, Median: 1, Pings: []float64{1}},
			{Uptime: math.NaN(), Loss: 0, Median: 1, Pings: []float64{1}},
			{Uptime: 21, Loss: 1, Median: math.NaN(), Pings: []float64{math.NaN()}},
		}}, nil
	})
	get := func() string {
		t.Helper()
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("uptime history: %d %s", response.Code, response.Body)
		}
		return response.Body.String()
	}
	body := get()
	if strings.Count(body, `class="history-uptime-background"`) != 2 ||
		!strings.Contains(body, `fill: #ff0000`) || !strings.Contains(body, `fill: #0000ff`) ||
		strings.Contains(body, `data-default-shade=`) ||
		strings.Count(body, `data-graph-series="0"`) < 2 || strings.Count(body, `data-graph-series="1"`) < 2 ||
		!strings.Contains(body, "Uptime: &lt;short&gt;") || !strings.Contains(body, "Link up: 1.5 days (RRDtool graph LAST)") {
		t.Fatalf("uptime backgrounds: %s", body)
	}
	d.ConfigureSmokeUptimeColors(nil)
	if body = get(); !strings.Contains(body, `data-default-shade="#ffd3d3"`) {
		t.Fatal("default uptime shading was not marked for theming")
	}
	d.ConfigureSmokeLossBackground(true)
	if body = get(); strings.Contains(body, "history-uptime-background") || strings.Contains(body, "Uptime: &lt;short&gt;") {
		t.Fatal("uptime background not suppressed by loss background")
	}
	d.ConfigureSmokeLossBackground(false)
	available = false
	if body = get(); strings.Contains(body, "history-uptime-background") || strings.Contains(body, "Uptime: &lt;short&gt;") {
		t.Fatal("uptime background shown without dynamic address")
	}
}
