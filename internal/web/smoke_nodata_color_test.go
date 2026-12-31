package web

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNativeDetailNoDataColor(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeNoDataColor(&[3]byte{0xf0, 0xe1, 0xd2})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 1, Until: 4, Step: 1, Points: []SmokeHistoryPoint{
			{Loss: math.NaN(), Median: math.NaN(), Pings: []float64{math.NaN()}},
			{Loss: 0, Median: 1, Pings: []float64{1}},
			{Loss: 1, Median: math.NaN(), Pings: []float64{math.NaN()}},
		}}, nil
	})
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK ||
		strings.Count(body, `class="history-nodata" style="fill: #f0e1d2"`) != 1 ||
		strings.Count(body, `class="history-loss-missing" style="fill: #f0e1d2"`) != 1 ||
		!strings.Contains(body, `class="legend-swatch legend-missing" style="background-color: #f0e1d2"`) ||
		strings.Count(body, `class="smoke-loss"`) != 2 {
		t.Fatalf("no-data shading did not distinguish unknown from zero and total loss: %d %s", response.Code, body)
	}
	d.ConfigureSmokeNoDataColor(nil)
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h", nil))
	if strings.Contains(response.Body.String(), "history-nodata") || strings.Contains(response.Body.String(), "#f0e1d2") {
		t.Fatal("clearing no-data color changed the default")
	}
}
