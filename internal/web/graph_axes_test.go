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
	"strings"
	"testing"
	"time"
)

func TestGenericAxesFollowTimeAndValues(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	for _, row := range []struct{ ts, value float64 }{{1704067440, 8}, {1704067200, 0}, {1704067260, 2}} {
		if err := d.Emit(Message{Type: "fping", Source: "p", TS: row.ts, Data: []map[string]any{{
			"host": "h", "avg": row.value, "min": row.value, "max": row.value, "loss": 0.25,
		}}}); err != nil {
			t.Fatal(err)
		}
	}
	card := d.cards()[0]
	if got := strings.Join(card.Lines, " "); got != "0.00,95.00 75.00,72.50 300.00,5.00" {
		t.Fatalf("time-proportional card points: %s", got)
	}
	if card.Axes.Label != "Latency (ms)" || card.Axes.Values != [5]string{"8", "6", "4", "2", "0"} ||
		card.Axes.Times[1].Timestamp != "2024-01-01T00:01:00Z" {
		t.Fatalf("card axes: %+v", card.Axes)
	}
	group := d.groupCharts()[0]
	if group.Axes.Values != card.Axes.Values || group.Axes.Times[1].Timestamp != card.Axes.Times[1].Timestamp {
		t.Fatalf("group axes: %+v", group.Axes)
	}
	for _, path := range []string{"/", "/group?source=p&group=g"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		for _, want := range []string{"Latency (ms)", "Time (UTC)", `title="8"`, `datetime="2024-01-01T00:01:00Z"`, `preserveAspectRatio="none"`} {
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), want) {
				t.Errorf("%s missing %q: %d %s", path, want, response.Code, response.Body)
			}
		}
	}
}

func TestGenericAxesMetricLabelsAndFormatting(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "g", Field: "loss", Presentation: &GraphPresentation{FormatY: "pcnt"}}})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{{"host": "h", "loss": 0.5, "min": 1.0, "max": 2.0, "avg": 1.5}}}); err != nil {
		t.Fatal(err)
	}
	axes := d.groupCharts()[0].Axes
	if axes.Label != "Packet loss (%)" || axes.Values != [5]string{"50%", "38%", "25%", "12%", "0%"} {
		t.Fatalf("formatted loss axes: %+v", axes)
	}
	if card := d.cardsForField("loss")[0]; card.Axes.Label != "Packet loss (fraction)" {
		t.Fatalf("loss card axis: %+v", card.Axes)
	}
	d.ConfigureLayout(&Layout{IndexColumns: 1, IndexRows: 1, Rows: []LayoutRow{{Columns: []LayoutColumn{{
		Width: 12, Kind: "smokestack", Field: "loss", Presentation: &GraphPresentation{FormatY: "pcnt"},
	}}}}})
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/group?source=p&group=g", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Packet loss (%)") ||
		!strings.Contains(response.Body.String(), `title="50%"`) {
		t.Fatalf("formatted individual chart: %d %s", response.Code, response.Body)
	}
	logs, _ := NewDashboard(5)
	logs.ConfigureTargets([]Target{{Source: "logs", Host: "/log", Groups: []string{"g"}}})
	if err := logs.Emit(Message{Type: "logparse", Source: "logs", TS: 1, Data: []map[string]any{{"path": "/log", "load": 1.0, "temp": -1.0}}}); err != nil {
		t.Fatal(err)
	}
	if label := logs.groupCharts()[0].Axes.Label; label != "Value (mixed metrics)" {
		t.Fatalf("mixed metric label = %q", label)
	}
	if ticks := logs.groupCharts()[0].Axes.Values; ticks != [5]string{"1", "0.5", "0", "-0.5", "-1"} {
		t.Fatalf("negative metric ticks: %v", ticks)
	}
	for _, card := range logs.cards() {
		if card.Axes.Label != card.Metric {
			t.Errorf("metric label = %q, want %q", card.Axes.Label, card.Metric)
		}
	}
	extreme := graphValueTicks(-math.MaxFloat64, math.MaxFloat64, "pcnt", true)
	for _, tick := range extreme {
		if strings.Contains(tick, "Inf") || strings.Contains(tick, "NaN") {
			t.Fatalf("extreme ticks: %v", extreme)
		}
	}
}

func TestGenericTimeTicksEdgeCases(t *testing.T) {
	ticks, notice := graphTimeTicks(100.5, 101.5, true)
	if notice != "" || len(ticks) != 5 || ticks[0].Timestamp != "1970-01-01T00:01:40.5Z" ||
		ticks[2].Timestamp != "1970-01-01T00:01:41Z" || ticks[4].Timestamp != "1970-01-01T00:01:41.5Z" {
		t.Fatalf("fractional ticks: %+v %q", ticks, notice)
	}
	for _, invalid := range [][2]float64{{math.Inf(-1), 0}, {0, math.Inf(1)}, {2, 1}, {-1e20, 1e20}} {
		if ticks, notice := graphTimeTicks(invalid[0], invalid[1], true); len(ticks) != 0 || notice != "Time unavailable" {
			t.Fatalf("invalid range %v: %+v %q", invalid, ticks, notice)
		}
	}
}

func TestGenericHistoryAxisSampleOffsetsAndEmpty(t *testing.T) {
	d, _ := NewDashboard(5)
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{{
		"host": "h", "avg": 2.0, "min": 2.0, "max": 2.0, "loss": 0.0,
	}}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		series      HistorySeries
		first, last string
		status      int
	}{
		{"interval-start", HistorySeries{From: 100, Until: 130, Step: 10, Values: []float64{1, math.NaN(), 3}}, "1970-01-01T00:01:40Z", "1970-01-01T00:02:00Z", 200},
		{"interval-end", HistorySeries{From: 100, Until: 130, Step: 10, SampleOffset: 10, Values: []float64{1, math.NaN(), 3}}, "1970-01-01T00:01:50Z", "1970-01-01T00:02:10Z", 200},
		{"one", HistorySeries{From: 100, Until: 110, Step: 10, Values: []float64{1}}, "1970-01-01T00:01:40Z", "", 200},
		{"empty", HistorySeries{From: 100, Until: 110, Step: 10}, "", "", 200},
		{"overflow", HistorySeries{From: math.MaxInt64 - 1, Until: math.MaxInt64, Step: 10, SampleOffset: 10, Values: []float64{1}}, "", "", 502},
		{"span-overflow", HistorySeries{From: 0, Until: math.MaxInt64, Step: math.MaxInt64, Values: []float64{1, 2, 3}}, "", "", 502},
		{"beyond-range", HistorySeries{From: 100, Until: 110, Step: 10, SampleOffset: 10, Values: []float64{1, 2}}, "", "", 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d.ConfigureHistory(map[string]map[string]bool{"p": {"avg": true}}, func(context.Context, string, string, string, string, map[string]any) (HistorySeries, error) {
				return tc.series, nil
			})
			r := httptest.NewRecorder()
			d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/history?source=p&host=h&field=avg", nil))
			body := r.Body.String()
			if r.Code != tc.status {
				t.Fatalf("status %d: %s", r.Code, body)
			}
			if tc.first != "" && !strings.Contains(body, `datetime="`+tc.first+`"`) ||
				tc.last != "" && !strings.Contains(body, `datetime="`+tc.last+`"`) {
				t.Fatalf("missing sample times: %s", body)
			}
			if tc.name == "empty" && (!strings.Contains(body, "Time unavailable") || !strings.Contains(body, `title="—"`)) {
				t.Fatalf("empty graph fabricated labels: %s", body)
			}
			if (tc.name == "interval-start" || tc.name == "interval-end") && strings.Count(body, "<polyline") != 2 {
				t.Fatalf("missing-value gap lost: %s", body)
			}
			if tc.name == "one" && strings.Count(body, `class="history-time-tick`) != 1 {
				t.Fatalf("single sample has extra time ticks: %s", body)
			}
		})
	}
}

func TestBrowserGenericAxesAlign(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test graph axes in a browser")
	}
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}, {Source: "m", Host: "h", Groups: []string{"r"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "m", Name: "r", Kind: "mtr"}})
	for _, ts := range []float64{1704067200.123, 1704067260.456, 1704067440.789} {
		if err := d.Emit(Message{Type: "fping", Source: "p", TS: ts, Data: []map[string]any{{"host": "h", "avg": 2.0, "min": 1.0, "max": 4.0, "loss": 0.0}}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Emit(Message{Type: "fping_mtr", Source: "m", TS: 1, Data: []map[string]any{{
		"host": "h", "hops": []string{"a", "b", "c"}, "data": map[string]any{
			"a": map[string]any{"host": "a", "avg": 2.0, "min": 1.0, "max": 4.0, "loss": .25},
		},
	}}}); err != nil {
		t.Fatal(err)
	}
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/axis-test" {
			handler.ServeHTTP(w, r)
			return
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/targets", nil))
		live := httptest.NewRecorder()
		handler.ServeHTTP(live, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
		fmt.Fprintf(w, `<!doctype html><link rel="stylesheet" href="/static/dashboard.css">
<div id="fixture">%s%s</div><script>
const plots = [...document.querySelectorAll(".history-plot")];
let ok = plots.length >= 3;
for (const plot of plots) {
  const svg = plot.querySelector("svg").getBoundingClientRect();
  for (const axis of plot.querySelectorAll(".graph-y-axis")) {
    const ticks = axis.querySelectorAll("span");
    [5, 27.5, 50, 72.5, 95].forEach((p, i) => {
      const rect = ticks[i].getBoundingClientRect();
      ok = ok && Math.abs(rect.top + rect.height / 2 - (svg.top + svg.height * p / 100)) < 2;
    });
  }
  const x = plot.querySelector(".history-x-axis").getBoundingClientRect();
  ok = ok && Math.abs(x.left - svg.left) < 2 && Math.abs(x.width - svg.width) < 2;
  for (const tick of plot.querySelectorAll(".history-x-axis:not(.mtr-hop-axis) .history-time-tick")) {
    if (getComputedStyle(tick).display === "none") continue;
    const rect = tick.getBoundingClientRect();
    const edge = tick.classList.contains("is-first") ? rect.left : tick.classList.contains("is-last") ? rect.right : rect.left + rect.width / 2;
    ok = ok && Math.abs(edge - (svg.left + svg.width * parseFloat(tick.style.left) / 100)) < 2;
  }
  for (const tick of plot.querySelectorAll(".mtr-hop-axis span")) {
    if (getComputedStyle(tick).display === "none") continue;
    const rect = tick.getBoundingClientRect();
    const percent = parseFloat(tick.style.left);
    ok = ok && Math.abs(rect.left + rect.width / 2 - (svg.left + svg.width * percent / 100)) < 2;
  }
}
const plot = document.querySelector(".group-chart:not(:has(.mtr-route)) .history-plot");
let noOverlap = true;
for (const width of [250, 350, 650]) {
  plot.style.width = width + "px";
  const visible = [...plot.querySelectorAll(".history-x-axis:not(.mtr-hop-axis) .history-time-tick")]
    .filter(tick => getComputedStyle(tick).display !== "none")
    .map(tick => tick.getBoundingClientRect());
  for (let i = 1; i < visible.length; i++) noOverlap = noOverlap && visible[i - 1].right <= visible[i].left + .1;
}
plot.style.width = "350px";
const hidden = getComputedStyle(plot.querySelectorAll(".history-time-tick")[1]).display === "none";
plot.style.width = "250px";
const compact = getComputedStyle(plot.querySelectorAll(".history-time-tick")[2]).display === "none";
const table = document.querySelector(".mtr-table");
table.style.width = "140px";
table.focus();
table.scrollLeft = 40;
const tableUsable = document.activeElement === table && table.tabIndex === 0 &&
  table.getAttribute("aria-label") && table.scrollWidth > table.clientWidth && table.scrollLeft > 0;
document.body.dataset.result = ok + "|" + hidden + "|" + compact + "|" + noOverlap + "|" + Boolean(tableUsable);
</script>`, response.Body.String(), live.Body.String())
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking", "--no-first-run",
		"--user-data-dir="+filepath.Join(t.TempDir(), "chrome"), "--virtual-time-budget=5000", "--dump-dom", server.URL+"/axis-test")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="true|true|true|true|true"`) {
		t.Fatalf("browser axes: %v: %s", err, output)
	}
}
