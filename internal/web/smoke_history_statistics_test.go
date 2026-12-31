package web

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/rrd"
)

func TestSmokeHistoryIntervalStatistics(t *testing.T) {
	nan := math.NaN()
	points := []SmokeHistoryPoint{
		{Median: 0, Loss: 0},
		{Median: 2, Loss: nan},
		{Median: nan, Loss: 1},
		{Median: 4, Loss: .5},
		{Median: nan, Loss: nan},
	}
	summary := summarizeSmokeHistory(points, nil)
	if summary.AverageMedian != "2.00 ms" || summary.MinimumMedian != "0.00 ms" ||
		summary.MaximumMedian != "4.00 ms" || summary.MedianDeviation != "1.63 ms" ||
		summary.MedianDeviationRatio != "1.22" || summary.AverageLoss != "50.0%" ||
		summary.MinimumLoss != "0.0%" || summary.MaximumLoss != "100.0%" ||
		summary.LatestMedian != "—" || summary.LatestLoss != "—" ||
		summary.MedianIntervals != 3 || summary.LossIntervals != 3 || summary.Intervals != 5 {
		t.Fatalf("incorrect independent interval statistics: %+v", summary)
	}
	for _, points := range [][]SmokeHistoryPoint{
		nil, {{Median: nan, Loss: nan}}, {{Median: nan, Loss: 1}},
	} {
		summary := summarizeSmokeHistory(points, nil)
		if summary.AverageMedian != "—" || summary.MedianDeviation != "—" || summary.MedianDeviationRatio != "—" {
			t.Fatalf("invented median data for empty or lost intervals: %+v", summary)
		}
		if len(points) > 0 && points[0].Loss == 1 && summary.AverageLoss != "100.0%" {
			t.Fatalf("total loss became unknown: %+v", summary)
		}
	}
	for _, value := range []float64{0, .001, math.MaxFloat64 / 2} {
		points := []SmokeHistoryPoint{{Median: value, Loss: 0}, {Median: value, Loss: 0}}
		summary := summarizeSmokeHistory(points, nil)
		if summary.MedianDeviation != "0.00 ms" || summary.MedianDeviationRatio != "—" ||
			summary.AverageMedian != formatSmokeValue(value, 2)+" ms" {
			t.Fatalf("constant median statistics: %+v", summary)
		}
	}
	large := smokeIntervalStatistics([]SmokeHistoryPoint{{Median: 0}, {Median: math.MaxFloat64}},
		func(point SmokeHistoryPoint) float64 { return point.Median })
	if large.Average != math.MaxFloat64/2 || large.Deviation != math.MaxFloat64/2 {
		t.Fatalf("large finite measurements overflowed: %+v", large)
	}
}

func TestSmokeHistoryPlotAndStatisticsUseSeparateIntervals(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 0, Until: 20, Step: 10, StatisticsFrom: 100, StatisticsStep: 20,
			Points: []SmokeHistoryPoint{
				{Median: 2, Loss: 0, Pings: []float64{2}},
				{Median: 4, Loss: 0, Pings: []float64{4}},
			},
			StatisticsPoints: []SmokeHistoryPoint{
				{Median: 1, Loss: 0}, {Median: 3, Loss: 0}, {Median: 8, Loss: 0},
			},
			DetailStats: &SmokeDetailStatistics{
				MedianAverage: 3, MedianMinimum: 2, MedianMaximum: 4, MedianLast: math.NaN(),
				LossAverage: 25, LossMinimum: 0, LossMaximum: 50, LossLast: math.NaN(),
			},
		}, nil
	})
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK || strings.Count(body, `class="smoke-median"`) != 2 ||
		!strings.Contains(body, "<td>4.00 ms</td><td>1.00 ms</td><td>8.00 ms</td>") ||
		!strings.Contains(body, "Statistics use separately fetched intervals") ||
		!strings.Contains(body, `Final fetched interval ends at <time datetime="1970-01-01T00:02:40Z">`) ||
		!strings.Contains(body, "RRDtool graph statistics") ||
		!strings.Contains(body, "<td>3.00 ms</td><td>2.00 ms</td><td>4.00 ms</td><td>—</td>") ||
		!strings.Contains(body, "graph average / fetched deviation: 1.02") ||
		!strings.Contains(body, `data-history-scale="4"`) {
		t.Fatalf("plot/statistics interval separation: %d %s", response.Code, body)
	}
}

func TestSmokeHistoryStatisticsLocalAndSender(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "h", Name: "path / Friendly", FriendlyName: "Friendly", Groups: []string{"targets"}},
		{Source: "p~edge", Host: "h", Name: "path / Friendly [Edge]", FriendlyName: "Friendly", Groups: []string{"targets"}},
	})
	d.ConfigureGroupPlots([]GroupPlot{
		{Source: "p", Name: "targets", Field: "median"},
		{Source: "p~edge", Name: "targets", Field: "median"},
	})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "p~edge", LocalSource: "p", Host: "h", Sender: "Edge", History: true}})
	d.ConfigureSmokeHistory(map[string]bool{"p": true, "p~edge": true}, func(_ context.Context, _, _, _ string, _ int64, _ map[string]any) (SmokeHistorySeries, error) {
		nan := math.NaN()
		return SmokeHistorySeries{From: 0, Until: 30, Step: 10, Points: []SmokeHistoryPoint{
			{Median: 0, Loss: 0, Pings: []float64{0}},
			{Median: 4, Loss: 1, Pings: []float64{nan}},
			{Median: nan, Loss: nan, Pings: []float64{nan}},
		}}, nil
	})
	for _, source := range []string{"p", "p~edge"} {
		for _, path := range []string{
			"/smoke-history?source=" + source + "&host=h",
			"/smoke-history?source=" + source + "&host=h&embedded=1&index=0",
			"/fragments/smoke-overview?source=" + source + "&group=targets",
		} {
			response := httptest.NewRecorder()
			d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
			body := response.Body.String()
			if response.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", path, response.Code, body)
			}
			if strings.HasPrefix(path, "/smoke-history") {
				if !strings.Contains(body, "Final fetched interval median</span><strong class=\"history-stat-value\">Unknown") ||
					!strings.Contains(body, `datetime="1970-01-01T00:00:30Z"`) {
					t.Errorf("%s: final unknown or its timestamp missing", path)
				}
				if !strings.Contains(path, "embedded=1") && !strings.Contains(body, "History: Friendly") {
					t.Errorf("%s: friendly name missing", path)
				}
			}
			for _, expected := range []string{
				"<caption>Fetched AVERAGE interval statistics</caption>", `scope="row">Median latency`,
				`data-history-statistic="median"`, "<td>2.00 ms</td>", "<td>4.00 ms</td>", "<td>2 / 3</td>",
				"<td>50.0%</td>", "<td>100.0%</td>", "<td>—</td>", "Median standard deviation",
				"2.00 ms", "Average median / standard deviation", "1.00", "not MIN/MAX archive extrema",
			} {
				if !strings.Contains(body, expected) {
					t.Errorf("%s: missing %q", path, expected)
				}
			}
		}
	}
}

func TestSmokeHistoryStatisticsAgainstPerl(t *testing.T) {
	perl, command := os.Getenv("PERLRRD_PERL"), os.Getenv("REAL_RRDTOOL")
	if perl == "" || command == "" {
		t.Skip("set PERLRRD_PERL and REAL_RRDTOOL for the history statistics oracle")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "history.rrd")
	script := `use strict; use warnings; use JSON::PP; use RRDs; use Smokeping::RRDhelpers;
my ($path, $image) = @ARGV;
my $start = 1700000040;
RRDs::create($path, "--start", $start-10, "--step", 10,
 "DS:uptime:GAUGE:20:0:U", "DS:loss:GAUGE:20:0:3", "DS:median:GAUGE:20:0:U",
 "DS:ping1:GAUGE:20:0:U", "DS:ping2:GAUGE:20:0:U", "DS:ping3:GAUGE:20:0:U",
 "RRA:AVERAGE:0.5:2:100", "RRA:MIN:0.5:2:100", "RRA:MAX:0.5:2:100");
my $create_error = RRDs::error(); die $create_error if $create_error;
my @samples = (
 [0,0], [0.002,0], [0.006,1], ["U",3], ["U",3], ["U","U"], ["U","U"],
 [0,0], [0,0], [0.01,0], [0.014,0], ["U","U"], ["U","U"]);
for my $i (0..$#samples) {
 my ($median, $loss) = @{$samples[$i]};
 RRDs::update($path, join(":", $start+$i*10, "U", $loss, $median, $median, $median, $median));
 my $err = RRDs::error(); die $err if $err;
}
my $deviation = Smokeping::RRDhelpers::get_stddev($path, "median", "AVERAGE", $start, $start+120);
my ($printed) = RRDs::graph($image, "--imgformat", "SVG", "--start", $start, "--end", $start+120,
 "--width", 600, "--height", 80,
 "DEF:m=$path:median:AVERAGE", "DEF:l=$path:loss:AVERAGE", "CDEF:p=l,3,/,100,*",
 "DEF:x=$path:median:MAX",
 "PRINT:m:AVERAGE:%0.12le", "PRINT:m:MIN:%0.12le", "PRINT:m:MAX:%0.12le",
 "PRINT:p:AVERAGE:%0.12le", "PRINT:p:MIN:%0.12le", "PRINT:p:MAX:%0.12le",
 "PRINT:x:MAX:%0.12le");
my $err = RRDs::error(); die $err if $err;
print encode_json({deviation => $deviation, printed => [map {0+$_} @$printed]});
`
	data, err := exec.Command(perl, "-I", "../../SmokePing/lib", "-e", script, path, filepath.Join(dir, "oracle.svg")).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl history statistics: %v: %s", err, data)
	}
	var oracle struct {
		Deviation float64   `json:"deviation"`
		Printed   []float64 `json:"printed"`
	}
	if err := json.Unmarshal(data, &oracle); err != nil || len(oracle.Printed) != 7 {
		t.Fatalf("invalid Perl statistics: %v: %s", err, data)
	}
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{
		Command: command, BaseDir: dir, Filename: path, Step: 10, Pings: 3,
		Archives: []string{"RRA:AVERAGE:0.5:2:100", "RRA:MIN:0.5:2:100", "RRA:MAX:0.5:2:100"},
	})
	if err != nil {
		t.Fatal(err)
	}
	history, err := store.GetSmoke(context.Background(), path, 1700000040, 1700000160)
	if err != nil {
		t.Fatal(err)
	}
	points := make([]SmokeHistoryPoint, len(history.Points))
	for i, point := range history.Points {
		points[i] = SmokeHistoryPoint{Median: point.Median, Loss: point.Loss, Pings: point.Pings}
	}
	median := smokeIntervalStatistics(points, func(point SmokeHistoryPoint) float64 { return point.Median })
	loss := smokeIntervalStatistics(points, func(point SmokeHistoryPoint) float64 { return point.Loss })
	actual := []float64{median.Average / 1000, median.Minimum / 1000, median.Maximum / 1000,
		loss.Average * 100, loss.Minimum * 100, loss.Maximum * 100, median.Deviation / 1000}
	expected := append(append([]float64(nil), oracle.Printed[:6]...), oracle.Deviation)
	for i, value := range actual {
		if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value-expected[i]) > 1e-9 {
			t.Errorf("statistic %d: Go=%g Perl=%g", i, value, expected[i])
		}
	}
	if history.Step != 20 || median.Count != 3 || loss.Count != 4 || median.Maximum/1000 >= oracle.Printed[6] {
		t.Fatalf("fixture did not distinguish AVERAGE intervals from MAX archive extrema: %+v, %+v", median, oracle)
	}
	summary := summarizeSmokeHistory(points, nil)
	if summary.LatestMedian != "—" || summary.LatestLoss != "—" ||
		summary.MedianDeviationRatio != formatSmokeValue(oracle.Printed[0]/oracle.Deviation, 2) {
		t.Fatalf("incorrect ratio or final unknown interval: %+v", summary)
	}
}
