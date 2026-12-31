package web

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPublicStatusHandlerEscapesAndRendersGaps(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	latency, loss := 42.0, 10.0
	handler := NewPublicStatusHandler(func(context.Context) (PublicStatusPage, error) {
		return PublicStatusPage{AsOf: now, Targets: []PublicStatusTarget{
			{Alias: `<script>alert(1)</script>`, Status: "critical", Partial: true, History: []PublicStatusPoint{
				{Time: now.Add(-time.Hour), LatencyMS: &latency, LossPC: &loss},
				{Time: now.Add(-30 * time.Minute)},
				{Time: now, LatencyMS: &latency, LossPC: &loss},
			}},
			{Alias: "secondary", Status: "maintenance"},
		}}, nil
	})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/status", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK || strings.Contains(body, "<script>") ||
		!strings.Contains(body, "&lt;script&gt;") || !strings.Contains(body, "Overall status: <strong>critical</strong>") ||
		!strings.Contains(body, "partial (up to 24 hours)") || !strings.Contains(body, "Scheduled maintenance") ||
		strings.Contains(body, "ZgotmplZ") {
		t.Fatalf("unexpected response %d: %s", response.Code, body)
	}
	if response.Header().Get("Referrer-Policy") != "strict-origin-when-cross-origin" ||
		!strings.Contains(response.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("unexpected status policy headers: %v", response.Header())
	}
	if count := strings.Count(publicChart([]PublicStatusPoint{
		{Time: now.Add(-time.Hour), LatencyMS: &latency},
		{Time: now.Add(-30 * time.Minute)},
		{Time: now, LatencyMS: &latency},
	}, now, false).Path, " M "); count != 2 {
		t.Fatalf("missing observations must break graph lines, got %d segments", count)
	}
}

func TestPublicChartAxesMatchWindowAndValues(t *testing.T) {
	now := time.Date(2026, 1, 1, 1, 0, 0, 0, time.FixedZone("other", 2*60*60))
	latency, loss := 0.000012, 100.0
	points := []PublicStatusPoint{
		{Time: now.Add(-24 * time.Hour), LatencyMS: &latency, LossPC: &loss},
		{Time: now.Add(-time.Hour)},
		{Time: now, LatencyMS: &latency, LossPC: &loss},
	}
	chart := publicChart(points, now, false)
	if chart.Maximum != "1.2e-05" || chart.Values != [5]string{"1.2e-05", "9e-06", "6e-06", "3e-06", "0"} ||
		len(chart.Times) != 5 || chart.Times[0].Timestamp != "2025-12-30T23:00:00Z" ||
		chart.Times[4].Timestamp != "2025-12-31T23:00:00Z" ||
		!strings.Contains(chart.Path, "M 0.00 0.00") || !strings.Contains(chart.Path, "M 480.00 0.00") {
		t.Fatalf("unexpected latency chart: %+v", chart)
	}
	lossChart := publicChart(points, now, true)
	if lossChart.Values != [5]string{"100", "75", "50", "25", "0"} || !strings.Contains(lossChart.Path, "M 480.00 0.00") {
		t.Fatalf("unexpected loss chart: %+v", lossChart)
	}
	if publicChart(nil, now, false).Available {
		t.Fatal("empty history must not produce an available chart")
	}
}

func TestPublicStatusIndexAnchorsAreUniqueAndPublic(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	handler := NewPublicStatusHandler(func(context.Context) (PublicStatusPage, error) {
		return PublicStatusPage{AsOf: now, Targets: []PublicStatusTarget{
			{Alias: `Same <alias>`, Status: "healthy", MaintenanceNotice: "Planned work"},
			{Alias: `Same <alias>`, Status: "maintenance"},
		}}, nil
	})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/status", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected response %d: %s", response.Code, body)
	}
	for _, expected := range []string{
		`href="#target-1">Same &lt;alias&gt;</a>`,
		`href="#target-1-latency">Latency chart</a>`,
		`href="#target-1-loss">Loss chart</a>`,
		`href="#target-1-maintenance">Maintenance</a>`,
		`href="#target-2">Same &lt;alias&gt;</a>`,
		`href="#target-2-latency">Latency chart</a>`,
		`href="#target-2-loss">Loss chart</a>`,
		`href="#target-2-maintenance">Maintenance</a>`,
		`id="target-1"`, `id="target-1-charts"`, `id="target-1-close"`, `id="target-1-latency"`, `id="target-1-loss"`, `id="target-1-maintenance"`,
		`id="target-2"`, `id="target-2-charts"`, `id="target-2-close"`, `id="target-2-latency"`, `id="target-2-loss"`, `id="target-2-maintenance"`,
		"History coverage: unavailable", "Overall status:",
	} {
		if !strings.Contains(body, expected) {
			t.Errorf("response missing %q", expected)
		}
	}
	for _, id := range []string{"target-1", "target-1-charts", "target-1-close", "target-1-latency", "target-1-loss", "target-1-maintenance",
		"target-2", "target-2-charts", "target-2-close", "target-2-latency", "target-2-loss", "target-2-maintenance"} {
		if count := strings.Count(body, `id="`+id+`"`); count != 1 {
			t.Errorf("anchor id %q occurs %d times, want exactly once", id, count)
		}
	}
	publicOnly := strings.ReplaceAll(body, `href="/ui/view.css"`, "")
	publicOnly = strings.ReplaceAll(publicOnly, `src="/ui/view.js"`, "")
	if strings.Contains(publicOnly, `href="/`) || strings.Contains(publicOnly, "src=") ||
		strings.Contains(publicOnly, "internal/target") || strings.Contains(publicOnly, "private-route") {
		t.Fatalf("public page contains a private route or asset reference: %s", body)
	}
}

func TestPublicStatusRejectsUnexpectedRequestsAndFailures(t *testing.T) {
	handler := NewPublicStatusHandler(func(context.Context) (PublicStatusPage, error) {
		return PublicStatusPage{}, errors.New("private target path must not be exposed")
	})
	for _, test := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/status?target=secret", http.StatusNotFound},
		{http.MethodGet, "/status/secret", http.StatusNotFound},
		{http.MethodPost, "/status", http.StatusMethodNotAllowed},
		{http.MethodGet, "/status", http.StatusServiceUnavailable},
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(test.method, test.path, nil))
		if response.Code != test.status || strings.Contains(response.Body.String(), "private target") {
			t.Errorf("%s %s: %d %q", test.method, test.path, response.Code, response.Body.String())
		}
	}
}

func TestPublicStatusOverallOrdering(t *testing.T) {
	for _, test := range []struct {
		statuses []string
		want     string
	}{
		{[]string{"maintenance", "maintenance"}, "maintenance"},
		{[]string{"maintenance", "healthy"}, "healthy"},
		{[]string{"healthy", "unknown"}, "unknown"},
		{[]string{"unknown", "warning"}, "warning"},
		{[]string{"warning", "critical"}, "critical"},
	} {
		got := "maintenance"
		for _, raw := range test.statuses {
			status := publicStatusName(raw)
			if publicStatusRank(status) > publicStatusRank(got) {
				got = status
			}
		}
		if got != test.want {
			t.Errorf("%v: got %q, want %q", test.statuses, got, test.want)
		}
	}
}

func TestPublicSmokeHistoryBoundedAndPartialFallback(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)
	d, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	d.ConfigureSmokeHistory(map[string]bool{"source": true}, nil)
	d.ConfigureSmokePlotHistory(func(_ context.Context, source, host, span string, end int64, row map[string]any, width int) (SmokeHistorySeries, error) {
		if source != "source" || host != "host" || span != "-1d" || end != now.Unix() || row["host"] != "host" || width != 480 {
			t.Fatal("unexpected history request")
		}
		return SmokeHistorySeries{
			From: now.Unix() - 86400, Until: now.Unix(), Step: 43200,
			Points: []SmokeHistoryPoint{{Median: 12, Loss: .25}, {Median: 14, Loss: 0}},
		}, nil
	})
	points, partial := d.PublicSmokeHistory(context.Background(), "source", "host", now, time.Minute)
	if partial || len(points) != 2 || *points[0].LatencyMS != 12 || *points[0].LossPC != 25 {
		t.Fatalf("unexpected archive history: %+v partial=%v", points, partial)
	}
	d.targets[targetKey{source: "source", host: "host"}] = []sample{{
		ts: float64(now.Unix()), loss: .5, raw: []byte(`{"median":27}`),
	}}
	d.ConfigureSmokePlotHistory(func(context.Context, string, string, string, int64, map[string]any, int) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{}, errors.New("archive unavailable")
	})
	points, partial = d.PublicSmokeHistory(context.Background(), "source", "host", now, time.Minute)
	if !partial || len(points) != 1 || points[0].LatencyMS == nil || *points[0].LatencyMS != 27 || *points[0].LossPC != 50 {
		t.Fatalf("unexpected fallback: %+v partial=%v", points, partial)
	}
}

func TestPublicSmokeHistoryEmptyArchiveUsesLiveAndPreservesGaps(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)
	d, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	d.ConfigureSmokeHistory(map[string]bool{"source": true}, nil)
	d.ConfigureSmokePlotHistory(func(context.Context, string, string, string, int64, map[string]any, int) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: now.Unix() - 86400, Until: now.Unix(), Step: 86400,
			Points: []SmokeHistoryPoint{{Median: math.NaN(), Loss: math.NaN()}}}, nil
	})
	d.targets[targetKey{source: "source", host: "host"}] = []sample{
		{ts: float64(now.Add(-time.Hour).Unix()), loss: 0, raw: []byte(`{"median":2}`)},
		{ts: float64(now.Unix()), loss: 0, raw: []byte(`{"median":3}`)},
	}
	points, partial := d.PublicSmokeHistory(context.Background(), "source", "host", now, time.Minute)
	if !partial || len(points) != 3 || points[1].LatencyMS != nil || points[1].LossPC != nil {
		t.Fatalf("archive fallback lost its gap: %+v partial=%v", points, partial)
	}
}
