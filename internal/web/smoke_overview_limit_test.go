package web

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestSmokeOverviewLiveFallbackMaxRTT(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}, {Source: "p~edge", Host: "h", Groups: []string{"targets"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}, {Source: "p~edge", Name: "targets", Field: "median"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "p~edge", LocalSource: "p", Host: "h", Sender: "edge", History: true}})
	d.ConfigureSmokeHistory(map[string]bool{"p": true, "p~edge": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{}, errors.New("unavailable")
	})
	for _, source := range []string{"p", "p~edge"} {
		for i, median := range []float64{0.5, 1, 2, 0.5} {
			if err := d.Emit(Message{Type: "fping", Source: source, TS: float64(i + 1), Data: []map[string]any{{
				"host": "h", "cnt": 3, "data": []float64{median, median, median},
				"min": median, "max": median, "avg": median, "median": median, "loss": 0.0,
			}}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	d.ConfigureSmokeOverviewMaxRTT(0.001)
	for _, source := range []string{"p", "p~edge"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source="+source+"&group=targets", nil))
		body := response.Body.String()
		if response.Code != http.StatusOK || !strings.Contains(body, "RRD history unavailable; showing live samples.") ||
			strings.Count(body, `class="smoke-median"`) != 3 ||
			strings.Contains(body, `cx="200.00"`) || strings.Count(body, `class="smoke-loss"`) != 4 ||
			!strings.Contains(body, `data-scale-fraction="1">1`) {
			t.Fatalf("%s live limit: %d %s", source, response.Code, body)
		}
	}
	for _, chart := range d.overviewGroups() {
		if len(chart.SmokeMedianLines) != 1 || strings.Contains(chart.SmokeMedianLines[0], "300.00") ||
			!strings.Contains(chart.SmokeMedianLines[0], "100.00") {
			t.Fatalf("%s: excluded sample did not break the median line: %+v", chart.Source, chart.SmokeMedianLines)
		}
	}
	for _, chart := range d.groupCharts() {
		if len(chart.Smoke) != 4 || !chart.Smoke[2].HasMedian || chart.Maximum != "" && chart.Maximum != "2" {
			t.Fatalf("overview limit changed regular chart: %+v", chart)
		}
	}
	d.ConfigureSmokeOverviewMaxRTT(0.0001)
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source=p&group=targets", nil))
	if !strings.Contains(response.Body.String(), "No latency samples within the configured overview limit.") ||
		strings.Contains(response.Body.String(), `class="smoke-median"`) ||
		strings.Count(response.Body.String(), `class="smoke-loss"`) != 4 {
		t.Fatalf("all-limited live samples: %s", response.Body)
	}
}

func TestSmokeOverviewLiveLimitWithoutReplyDistribution(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{}, errors.New("unavailable")
	})
	for i, median := range []float64{0, 1, 2} {
		if err := d.Emit(Message{Type: "fping", Source: "p", TS: float64(i + 1), Data: []map[string]any{{
			"host": "h", "min": median, "max": median, "avg": median, "median": median, "loss": 0.0,
		}}}); err != nil {
			t.Fatal(err)
		}
	}
	d.ConfigureSmokeOverviewMaxRTT(0.001)
	charts := d.overviewGroups()
	if len(charts) != 1 || len(charts[0].Smoke) != 0 || len(charts[0].Series) != 1 ||
		len(charts[0].Series[0].Lines) != 1 || strings.Contains(charts[0].Series[0].Lines[0], "300.00") ||
		!strings.Contains(charts[0].Series[0].Lines[0], "0.00,") || !strings.Contains(charts[0].Series[0].Lines[0], "150.00,") {
		t.Fatalf("invalid limited fallback line: %+v", charts)
	}
	d.ConfigureSmokeOverviewMaxRTT(0)
	charts = d.overviewGroups()
	if !strings.Contains(charts[0].Series[0].Lines[0], "300.00,") {
		t.Fatal("disabled limit did not retain the high sample")
	}
}

func TestSmokeOverviewMaxRTT(t *testing.T) {
	points := []SmokeHistoryPoint{
		{Loss: 0, Median: 1, Pings: []float64{1, 1, 1}},
		{Loss: 0, Median: 2, Pings: []float64{2, 2, 2}},
		{Loss: 0, Median: 0.5, Pings: []float64{0.5, 0.5, 0.5}},
	}

	limited := limitOverviewPoints(points, 0.001)
	if math.IsNaN(limited[0].Median) || !math.IsNaN(limited[1].Median) || !math.IsNaN(limited[1].Pings[0]) ||
		math.IsNaN(limited[2].Median) || points[1].Median != 2 || points[1].Pings[0] != 2 {
		t.Fatalf("unexpected or mutated points: %#v %#v", limited, points)
	}
	if math.IsNaN(limitOverviewPoints(points, 0)[1].Median) {
		t.Fatal("zero limit did not preserve the default")
	}

	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}, {Source: "p~edge", Host: "h", Groups: []string{"targets"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}, {Source: "p~edge", Name: "targets", Field: "median"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "p~edge", LocalSource: "p", Host: "h", Sender: "edge", History: true}})
	d.ConfigureSmokeHistory(map[string]bool{"p": true, "p~edge": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 0, Until: 3, Step: 1, Points: points}, nil
	})
	d.ConfigureSmokeOverviewMaxRTT(0.001)
	if err := d.ConfigureSmokeComparisons([]SmokeComparisonTarget{{Source: "c", Group: "g", Members: []SmokeComparisonMember{{Source: "p", Host: "h"}}}}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/fragments/smoke-overview?source=p&group=targets", "/fragments/smoke-overview?source=p~edge&group=targets", "/smoke-multihost?source=c&group=g&overview=1"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		body := response.Body.String()
		if response.Code != http.StatusOK || strings.Contains(body, `cx="150.00"`) {
			t.Fatalf("%s: clipped median shown: %d %s", path, response.Code, body)
		}
		if strings.Contains(path, "smoke-overview") && !strings.Contains(body, "2.00 ms") {
			t.Fatalf("unclipped statistics lost: %s", body)
		}
		if strings.Contains(path, "smoke-overview") && !strings.Contains(body, `data-scale-fraction="1">1`) {
			t.Fatalf("overview axis did not use clipped scale: %s", body)
		}
	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-multihost?source=c&group=g", nil))
	if !strings.Contains(response.Body.String(), `cx="150.00"`) {
		t.Fatalf("overview limit affected detail: %s", response.Body)
	}
	d.ConfigureSmokeOverviewMaxRTT(0.0001)
	for _, path := range []string{"/fragments/smoke-overview?source=p&group=targets", "/smoke-multihost?source=c&group=g&overview=1"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if !strings.Contains(response.Body.String(), "within the configured overview limit") {
			t.Fatalf("%s: clipped data not distinguished from missing data: %s", path, response.Body)
		}
	}
}

func TestSmokeOverviewLimitAgainstRRD(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL for the overview limit oracle")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "test.rrd")
	run := func(args ...string) string {
		t.Helper()
		output, err := exec.Command(command, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("rrdtool %v: %v: %s", args, err, output)
		}
		return string(output)
	}
	run("create", path, "--start", "1700000030", "--step", "10",
		"DS:median:GAUGE:20:0:U", "RRA:AVERAGE:0.5:1:20")
	run("update", path, "1700000040:0", "1700000050:0.0005", "1700000060:0.001", "1700000070:0.0015")
	output := run("graph", filepath.Join(dir, "test.svg"), "--start", "1700000030", "--end", "1700000070", "--step", "10",
		fmt.Sprintf("DEF:m=%s:median:AVERAGE", path), "CDEF:lim=m,0,0.001,LIMIT",
		"PRINT:lim:MIN:%0.6lf", "PRINT:lim:MAX:%0.6lf", "PRINT:lim:AVERAGE:%0.6lf")
	lines := strings.Fields(output)
	if len(lines) != 4 {
		t.Fatalf("unexpected RRD graph output: %q", output)
	}
	points := []SmokeHistoryPoint{{Median: 0}, {Median: 0.5}, {Median: 1}, {Median: 1.5}}
	stats := smokeIntervalStatistics(limitOverviewPoints(points, 0.001), func(point SmokeHistoryPoint) float64 { return point.Median })
	for i, value := range []float64{stats.Minimum, stats.Maximum, stats.Average} {
		want, err := strconv.ParseFloat(lines[i+1], 64)
		if err != nil || math.Abs(value/1000-want) > 1e-9 {
			t.Fatalf("Go statistic %d = %g seconds; RRD = %q", i, value/1000, lines[i+1])
		}
	}
}
