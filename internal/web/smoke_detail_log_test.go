package web

import (
	"context"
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

func TestSmokeDetailLogarithmic(t *testing.T) {
	points := []SmokeHistoryPoint{
		{Loss: 0, Median: 0, Pings: []float64{0}},
		{Loss: 0, Median: 0.1, Pings: []float64{0.1}},
		{Loss: 0, Median: 1, Pings: []float64{1}},
		{Loss: 0, Median: 10, Pings: []float64{10}},
		{Loss: 0, Median: 100, Pings: []float64{100}},
		{Loss: math.NaN(), Median: math.NaN(), Pings: []float64{math.NaN()}},
	}
	columns, ok := smokeHistoryChartWithScale(points, 10, true)
	if !ok {
		t.Fatal("valid logarithmic points rejected")
	}
	for i, want := range []string{"90.00", "90.00", "47.50", "5.00", "-37.50"} {
		if columns[i].Median != want {
			t.Errorf("point %d = %s, want %s", i, columns[i].Median, want)
		}
	}
	if columns[5].HasMedian || len(smokeMedianLines(columns)) != 1 {
		t.Fatalf("unknown median was connected: %#v", columns)
	}
	for _, maximum := range []float64{math.SmallestNonzeroFloat64, 0.05, 0.1, 10, 11, math.MaxFloat64} {
		columns, ok := smokeHistoryChartWithScale([]SmokeHistoryPoint{{Median: maximum, Pings: []float64{maximum}}}, 0, true)
		summary := smokeHistorySummary{}
		summary.setLogScale(maximum)
		if !ok || summary.Floor <= 0 || summary.Floor >= summary.Scale ||
			strings.ContainsAny(columns[0].Median, "INa") || strings.ContainsAny(strings.Join(summary.Axis[:], ""), "INa") {
			t.Fatalf("invalid scale for %g: %+v %+v logs %g %g", maximum, summary, columns, math.Log(summary.Floor), math.Log(summary.Scale))
		}
	}
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 0, Until: 6, Step: 1, Points: points}, nil
	})
	d.ConfigureSmokeDetailMaxRTT(0.01)
	d.ConfigureSmokeDetailLogarithmic(true)
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h", nil))
	body := response.Body.String()
	for _, want := range []string{
		`data-history-scale="10"`, `data-history-floor="0.1"`, `data-history-logarithmic="true"`,
		`data-scale-fraction="0.5">1`, `data-scale-fraction="0">0.1`, "100.00 ms",
		`viewBox="0 5 300 85" overflow="hidden"`,
	} {
		if response.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("missing %q: %d %s", want, response.Code, body)
		}
	}
}

func TestSmokeDetailLogBoundsAgainstRRD(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL for the logarithmic scale oracle")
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
	run("update", path, "1700000040:0", "1700000050:0.00005", "1700000060:0.001", "1700000070:0.02")
	for _, upper := range []float64{0.00005, 0.0001, 0.001, 0.02} {
		lower := 0.0001
		if upper > 0.01 {
			lower = 0.001
		}
		output := run("graphv", filepath.Join(dir, "test.svg"), "--start", "1700000030", "--end", "1700000070", "--step", "10",
			"--logarithmic", "--rigid", "--upper-limit", strconv.FormatFloat(upper, 'g', -1, 64),
			"--lower-limit", strconv.FormatFloat(lower, 'g', -1, 64),
			fmt.Sprintf("DEF:m=%s:median:AVERAGE", path), "LINE1:m#123456", "PRINT:m:MAX:%0.6lf")
		values := make(map[string]float64)
		for _, line := range strings.Split(output, "\n") {
			key, value, ok := strings.Cut(line, " = ")
			if ok && (key == "value_min" || key == "value_max" || key == "print[0]") {
				number, err := strconv.ParseFloat(strings.Trim(value, `"`), 64)
				if err != nil {
					t.Fatal(err)
				}
				values[key] = number
			}
		}
		gotLow, gotHigh := smokeLogBounds(upper * 1000)
		if len(values) != 3 || math.Abs(values["value_min"]-gotLow/1000) > upper*1e-8 ||
			math.Abs(values["value_max"]-gotHigh/1000) > upper*1e-8 || math.Abs(values["print[0]"]-0.02) > 1e-8 {
			t.Fatalf("upper %g: RRD %q, Go bounds %g..%g ms", upper, output, gotLow, gotHigh)
		}
	}
}
