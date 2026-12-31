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

func TestSmokeDetailMaxRTT(t *testing.T) {
	points := []SmokeHistoryPoint{
		{Loss: 0, Median: 1, Pings: []float64{1}},
		{Loss: 0, Median: 2, Pings: []float64{2}},
		{Loss: 0, Median: 1, Pings: []float64{1}},
	}

	columns, ok := smokeHistoryChartWithMax(points, 1)
	if !ok || columns[0].Median != "5.00" || columns[1].Median != "-80.00" ||
		len(smokeMedianLines(columns)) != 1 {
		t.Fatalf("values were not scaled or connected through the clip: %#v", columns)
	}
	large, ok := smokeHistoryChartWithMax([]SmokeHistoryPoint{{Median: math.MaxFloat64, Loss: 0, Pings: []float64{1}}}, math.SmallestNonzeroFloat64)
	if !ok || strings.Contains(large[0].Median, "Inf") {
		t.Fatalf("nonfinite SVG coordinate: %#v", large)
	}
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 0, Until: 3, Step: 1, Points: points}, nil
	})
	for _, tc := range []struct {
		seconds float64
		limited bool
	}{
		{0, false}, {0.003, false}, {0.001, true},
	} {
		d.ConfigureSmokeDetailMaxRTT(tc.seconds)
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h", nil))
		body := response.Body.String()
		if response.Code != http.StatusOK || strings.Contains(body, `viewBox="0 5 300 85" overflow="hidden"`) != tc.limited {
			t.Fatalf("limit %v: status %d: %s", tc.seconds, response.Code, body)
		}
		if tc.limited && (!strings.Contains(body, `data-history-scale="1"`) || !strings.Contains(body, "2.00 ms") ||
			!strings.Contains(body, `data-scale-fraction="1">1`)) {
			t.Fatalf("limit changed statistics or failed to scale: %s", body)
		}
	}

}

func TestSmokeDetailLimitAgainstRRD(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL for the detail limit oracle")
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
	run("update", path, "1700000040:0.0005", "1700000050:0.001", "1700000060:0.002")
	output := run("graphv", filepath.Join(dir, "test.svg"), "--start", "1700000030", "--end", "1700000060", "--step", "10",
		"--rigid", "--upper-limit", "0.001", "--lower-limit", "0",
		fmt.Sprintf("DEF:m=%s:median:AVERAGE", path), "LINE1:m#123456", "PRINT:m:MAX:%0.6lf")
	values := make(map[string]float64)
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(line, " = ")
		if ok && (key == "value_max" || key == "print[0]") {
			number, err := strconv.ParseFloat(strings.Trim(value, `"`), 64)
			if err != nil {
				t.Fatal(err)
			}
			values[key] = number
		}
	}
	points := []SmokeHistoryPoint{{Median: 0.5}, {Median: 1}, {Median: 2}}
	stats := smokeIntervalStatistics(points, func(point SmokeHistoryPoint) float64 { return point.Median })
	if len(values) != 2 || math.Abs(values["value_max"]-0.001) > 1e-9 || math.Abs(values["print[0]"]-stats.Maximum/1000) > 1e-9 {
		t.Fatalf("RRD scale and unmodified maximum: %q, Go maximum %v ms", output, stats.Maximum)
	}
}
