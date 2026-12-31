package web

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSmokeHistoryNavigationAndInspection(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	end := time.Now().Unix() - 3*3600
	var gotEnd int64
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(_ context.Context, _, _, span string, until int64, _ map[string]any) (SmokeHistorySeries, error) {
		if span != "-1h" {
			t.Errorf("unexpected span %q", span)
		}
		gotEnd = until
		nan := math.NaN()
		return SmokeHistorySeries{From: 90, Until: 120, Step: 10, Points: []SmokeHistoryPoint{
			{Loss: 0.25, Median: 3, Pings: []float64{3}},
			{Loss: nan, Median: nan, Pings: []float64{nan}},
			{Loss: 1, Median: nan, Pings: []float64{nan}},
		}}, nil
	})
	q := url.Values{"source": {"p"}, "host": {"h"}, "range": {"1h"}, "until": {strconv.FormatInt(end, 10)}}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?"+q.Encode(), nil))
	body := response.Body.String()
	for _, want := range []string{
		"until=" + strconv.FormatInt(end-3600, 10), "until=" + strconv.FormatInt(end+3600, 10),
		"until=" + strconv.FormatInt(end, 10), "Previous window", "Next window", ">Latest</a>",
		"1970-01-01T00:01:40Z UTC - median 3.00 ms, loss 25.0%",
		"1970-01-01T00:01:50Z UTC - median unknown, loss unknown",
		"1970-01-01T00:02:00Z UTC - median unknown, loss 100.0%",
		`data-history-inspect`, `tabindex="0"`, `data-history-inspection`,
		`class="history-loss-plot"`, `class="history-loss-missing"`, `height="100.00"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	if response.Code != http.StatusOK || gotEnd != end {
		t.Fatalf("anchor lost: status %d, end %d", response.Code, gotEnd)
	}
	q.Set("compare", "1")
	request := httptest.NewRequest(http.MethodGet, "/smoke-history?"+q.Encode(), nil)
	request.Header.Set("HX-Request", "true")
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || strings.Count(response.Body.String(), "until="+strconv.FormatInt(end, 10)) < 7 {
		t.Fatalf("comparison lost its shared anchor: %d %s", response.Code, response.Body)
	}
}

func TestSmokeHistoryInvalidEndAndTimestamps(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	calls := 0
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		calls++
		return SmokeHistorySeries{From: math.MaxInt64 - 1, Until: math.MaxInt64, Step: 10, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	for _, value := range []string{"-1", "0", "1", "3600", "invalid", "9223372036854775807", strconv.FormatInt(time.Now().Unix()+3600, 10)} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h&until="+value, nil))
		if response.Code != http.StatusBadRequest || calls != 0 {
			t.Fatalf("invalid until %q: %d, fetch calls %d", value, response.Code, calls)
		}

	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h", nil))
	if response.Code != http.StatusBadGateway {
		t.Fatalf("overflowing sample timestamps: %d %s", response.Code, response.Body)
	}
}

func TestSmokeHistoryInspectionBoundsLargeSeries(t *testing.T) {
	points := make([]SmokeHistoryPoint, maxSmokeInspectionPoints+500)
	for i := range points {
		points[i] = SmokeHistoryPoint{Loss: 0, Median: float64(i), Pings: []float64{float64(i)}}
	}
	columns, valid := smokeHistoryChart(points)
	if !valid {
		t.Fatal("invalid fixture")
	}
	inspection, valid := inspectSmokeHistory(SmokeHistorySeries{From: 0, Until: int64(len(points)), Step: 1, Points: points}, columns)
	if !valid || len(inspection) != maxSmokeInspectionPoints || inspection[0].Center != "0.00" ||
		inspection[len(inspection)-1].Center != "300.00" || inspection[len(inspection)-1].Index != maxSmokeInspectionPoints-1 {
		t.Fatalf("unexpected bounded inspection: count=%d valid=%v", len(inspection), valid)
	}
}
