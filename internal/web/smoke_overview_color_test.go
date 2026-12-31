package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNativeOverviewMedianColors(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "h", Groups: []string{"targets"}},
		{Source: "p~edge", Host: "h", Color: "#abcdef", Groups: []string{"targets"}},
	})
	d.ConfigureGroupPlots([]GroupPlot{
		{Source: "p", Name: "targets", Field: "median"},
		{Source: "p~edge", Name: "targets", Field: "median"},
	})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "p~edge", LocalSource: "p", Host: "h", Sender: "Edge", History: true}})
	d.ConfigureSmokeOverviewMedianColor(&[3]byte{0x12, 0xab, 0xef})
	d.ConfigureSmokeHistory(map[string]bool{"p": true, "p~edge": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 0, Until: 2, Step: 1, Points: []SmokeHistoryPoint{
			{Loss: 0, Median: 1, Pings: []float64{1}},
			{Loss: 0, Median: 2, Pings: []float64{2}},
		}}, nil
	})
	for _, source := range []string{"p", "p~edge"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source="+source+"&group=targets", nil))
		body := response.Body.String()
		if response.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", source, response.Code, body)
		}
		color := "#12abef"
		if source != "p" {
			color = "#abcdef"
		}
		for _, style := range []string{`style="stroke: ` + color + `"`, `style="fill: ` + color + `"`} {
			if !strings.Contains(body, style) {
				t.Errorf("%s unexpected %s: %s", source, style, body)
			}
		}
		if source != "p" && strings.Contains(body, "#12abef") {
			t.Errorf("local color leaked into sender overview: %s", body)
		}
	}
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 10, Data: []map[string]any{
		{"host": "h", "cnt": 1, "data": []float64{2}, "min": 2.0, "max": 2.0, "avg": 2.0, "median": 2.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	d.ConfigureSmokeHistory(map[string]bool{"p": true, "p~edge": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{}, errors.New("fixture history unavailable")
	})
	fallback := httptest.NewRecorder()
	d.Handler().ServeHTTP(fallback, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source=p&group=targets", nil))
	if !strings.Contains(fallback.Body.String(), "RRD history unavailable") || !strings.Contains(fallback.Body.String(), `style="fill: #12abef"`) {
		t.Fatalf("local fallback did not retain the median color: %s", fallback.Body)
	}
	d.ConfigureSmokeOverviewMedianColor(nil)
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source=p&group=targets", nil))
	if strings.Contains(response.Body.String(), "#12abef") {
		t.Fatal("clearing the color did not restore the default")
	}
}
