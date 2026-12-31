package web

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokeTimeTicksMatchPlottedSampleTimes(t *testing.T) {
	series := SmokeHistorySeries{From: 1704067200, Until: 1704067800, Step: 60, Points: make([]SmokeHistoryPoint, 7)}
	ticks, ok := smokeTimeTicks(series)
	if !ok || len(ticks) != 5 {
		t.Fatalf("ticks: %+v, valid %t", ticks, ok)
	}

	for i, want := range []struct{ x, timestamp string }{
		{"0.00", "2024-01-01T00:01:00Z"},
		{"50.00", "2024-01-01T00:02:00Z"},
		{"150.00", "2024-01-01T00:04:00Z"},
		{"200.00", "2024-01-01T00:05:00Z"},
		{"300.00", "2024-01-01T00:07:00Z"},
	} {
		if ticks[i].X != want.x || ticks[i].Timestamp != want.timestamp {
			t.Errorf("tick %d = %+v, want %+v", i, ticks[i], want)
		}
	}
	series.Points = series.Points[:1]
	ticks, ok = smokeTimeTicks(series)
	if !ok || len(ticks) != 1 || !ticks[0].First || ticks[0].Last {
		t.Fatalf("single sample: %+v, valid %t", ticks, ok)
	}
	series.From, series.Until = math.MaxInt64-1, math.MaxInt64
	if _, ok := smokeTimeTicks(series); ok {
		t.Fatal("accepted overflowing timestamps")
	}
}

func TestSmokeHistoryAxesRenderForOverviewAndDetail(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 1704067200, Until: 1704067500, Step: 60, Points: []SmokeHistoryPoint{
			{Loss: 0, Median: 1, Pings: []float64{1}},
			{Loss: 0, Median: 2, Pings: []float64{2}},
			{Loss: 0, Median: 3, Pings: []float64{3}},
			{Loss: 0, Median: 4, Pings: []float64{4}},
			{Loss: 0, Median: 8, Pings: []float64{8}},
		}}, nil
	})
	for _, path := range []string{"/smoke-history?source=p&host=h", "/fragments/smoke-overview?source=p&group=targets"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		body := response.Body.String()
		for _, expected := range []string{
			"Latency (ms)", "Time (UTC)", `data-scale-fraction="0.75">6`, `data-scale-fraction="0.25">2`,
			`x1="150.00" x2="150.00"`, `style="left: 50.000%"`, `datetime="2024-01-01T00:03:00Z"`,
		} {
			if !strings.Contains(body, expected) {
				t.Errorf("%s missing %q in %s", path, expected, body)
			}
		}
		if response.Code != http.StatusOK {
			t.Fatalf("%s returned %d", path, response.Code)
		}
	}
}

func TestBrowserSmokeAxesAndComparisonScale(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test graph axes in a browser")
	}
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeLossColors([]smokeping.DetailLossColor{{Threshold: 0, Color: [3]byte{255, 0, 0}, Label: "No loss"}})
	d.ConfigureSmokeHistoryPresentation([]SmokeHistoryRange{{Label: "one hour", Range: "1h"}}, 600, 200)
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 1704067200, Until: 1704067500, Step: 60, Points: []SmokeHistoryPoint{
			{Loss: 0, Median: 1, Pings: []float64{1}},
			{Loss: 0, Median: 2, Pings: []float64{2}},
			{Loss: 0, Median: 3, Pings: []float64{3}},
			{Loss: 0, Median: 4, Pings: []float64{4}},
			{Loss: 0, Median: 8, Pings: []float64{8}},
		}}, nil
	})
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/axis-test" {
			handler.ServeHTTP(w, r)
			return
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h&embedded=1&index=0", nil))
		fmt.Fprintf(w, `<!doctype html><link rel="stylesheet" href="/static/dashboard.css">
<div id="history"><div class="history-compare" data-unison-tolerance="0">
<select data-comparison-scale><option value="shared">Shared</option></select>%s</div></div>
<script src="/static/dashboard.js"></script><script>
const panel = document.querySelector(".history-panel");
const clone = panel.cloneNode(true);
clone.dataset.historyScale = "16";
clone.dataset.medianMaximum = "16";
panel.after(clone);
updateComparisonScale(document.querySelector(".history-compare"));
const fraction = panel.querySelector('[data-scale-fraction="0.75"]').textContent;
const transform = panel.querySelector("[data-history-latency]").getAttribute("transform");
const svg = panel.querySelector("[data-history-inspect]").getBoundingClientRect();
const axis = panel.querySelector(".history-x-axis").getBoundingClientRect();
const middle = panel.querySelectorAll(".history-time-tick")[2].getBoundingClientRect();
const aligned = Math.abs(svg.left - axis.left) < 2 && Math.abs(svg.width - axis.width) < 2 &&
  Math.abs(middle.left + middle.width / 2 - (svg.left + svg.width / 2)) < 2;
const lossGrid = panel.querySelector(".history-loss-plot .graph-grid");
const lossGridStyle = getComputedStyle(lossGrid.querySelector("line"));
const lossGridOK = lossGrid.previousElementSibling.tagName.toLowerCase() === "rect" &&
  lossGridStyle.pointerEvents === "none" && lossGridStyle.stroke !== "none";
const colorOK = getComputedStyle(panel.querySelector(".history-median-line")).stroke === "rgb(255, 0, 0)" &&
  panel.querySelector("[data-history-latency] .smoke-median") !== null;
panel.style.width = "360px";
const hidden = getComputedStyle(panel.querySelectorAll(".history-time-tick")[1]).display === "none";
document.body.dataset.result = fraction + "|" + transform + "|" + aligned + "|" + hidden + "|" + lossGridOK + "|" + colorOK;
</script>`, response.Body.String())
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=5000", "--dump-dom", server.URL+"/axis-test")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("browser: %v: %s", err, output)
	}
	if !strings.Contains(string(output), `data-result="12|translate(0 90) scale(1 0.5) translate(0 -90)|true|true|true|true"`) {
		t.Fatalf("axis alignment, responsive ticks or shared scale failed: %s", output)
	}
}

func TestBrowserSmokeLogarithmicComparison(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test logarithmic comparison in a browser")
	}
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeDetailLogarithmic(true)
	d.ConfigureSmokeLossColors([]smokeping.DetailLossColor{{Threshold: 0, Color: [3]byte{255, 0, 0}, Label: "No loss"}})
	d.ConfigureSmokeHistoryPresentation([]SmokeHistoryRange{{Label: "hour", Range: "1h"}, {Label: "day", Range: "1d"}}, 600, 200)
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(_ context.Context, _, _, span string, _ int64, _ map[string]any) (SmokeHistorySeries, error) {
		maximum := 1.0
		if span == "-1d" {
			maximum = 100
		}
		return SmokeHistorySeries{From: 0, Until: 2, Step: 1, Points: []SmokeHistoryPoint{
			{Median: 0.1, Pings: []float64{0.1}}, {Median: maximum, Pings: []float64{maximum}},
		}}, nil
	})
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/log-htmx-test" {
			fmt.Fprint(w, `<!doctype html><script src="/static/htmx.min.js" defer></script><script src="/static/dashboard.js" defer></script>
<div class="history-compare" data-unison-tolerance="0">
<select data-comparison-scale><option value="shared">Shared</option></select>
<section hx-get="/smoke-history?source=p&amp;host=h&amp;embedded=1&amp;index=0&amp;range=1h" hx-trigger="load" hx-swap="outerHTML"></section>
<section hx-get="/smoke-history?source=p&amp;host=h&amp;embedded=1&amp;index=1&amp;range=1d" hx-trigger="load" hx-swap="outerHTML"></section>
</div><script>
document.body.addEventListener("htmx:afterSettle", function () {
 setTimeout(function () {
  const panels = document.querySelectorAll(".history-panel");
  if (panels.length !== 2) return;
  const panel = Array.from(panels).find(p => p.dataset.historyScale === "1");
  if (panel && panel.querySelector('[data-scale-fraction="0"]').textContent === "1" &&
      panel.querySelector('[data-scale-fraction="1"]').textContent === "100")
    document.body.dataset.result = "ok";
 }, 0);
});
</script>`)
			return
		}
		if r.URL.Path != "/log-axis-test" {
			handler.ServeHTTP(w, r)
			return
		}
		var panels []string
		for i, span := range []string{"1h", "1d"} {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet,
				fmt.Sprintf("/smoke-history?source=p&host=h&embedded=1&index=%d&range=%s", i, span), nil))
			panels = append(panels, response.Body.String())
		}
		fmt.Fprintf(w, `<!doctype html><div class="history-compare" data-unison-tolerance="0">
<select data-comparison-scale><option value="shared">Shared</option><option value="independent">Independent</option></select>%s%s</div>
<script src="/static/dashboard.js"></script><script>
const comparison = document.querySelector(".history-compare");
const panel = comparison.querySelector(".history-panel");
const axis = n => panel.querySelector('[data-scale-fraction="' + n + '"]').textContent;
updateComparisonScale(comparison);
const matrix = panel.querySelector("[data-history-latency]").transform.baseVal.consolidate().matrix;
const pointY = matrix.d * 5 + matrix.f;
const shared = axis("1") === "100" && axis("0.5") === "10" && axis("0") === "1" &&
  panel.querySelector("[data-scale-minimum]").textContent === "1" && Math.abs(pointY - 90) < 0.001 &&
  panel.querySelector("[data-history-latency] .smoke-median") !== null &&
  getComputedStyle(panel.querySelector(".history-median-line")).stroke === "rgb(255, 0, 0)";
const selector = comparison.querySelector("select");
selector.value = "independent";
selector.dispatchEvent(new Event("change", {bubbles:true}));
const independent = axis("1") === "1" && axis("0") === "0.1" &&
  panel.querySelector("[data-scale-minimum]").textContent === "0.1";
document.body.dataset.result = shared && independent ? "ok" : "failed";
</script>`, panels[0], panels[1])
	}))
	defer server.Close()
	for _, path := range []string{"/log-axis-test", "/log-htmx-test"} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
			"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
			"--virtual-time-budget=5000", "--dump-dom", server.URL+path)
		output, err := cmd.CombinedOutput()
		cancel()
		if err != nil || !strings.Contains(string(output), `data-result="ok"`) {
			t.Fatalf("logarithmic comparison %s failed: %v: %s", path, err, output)
		}
	}
}

func TestLiveSmokeOverviewAxesUseSampleTimes(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureLayout(&Layout{IndexColumns: 1, IndexRows: 1, Rows: []LayoutRow{{Columns: []LayoutColumn{{Width: 12, Kind: "smoke"}}}}})
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, nil)
	for _, timestamp := range []float64{1704067200, 1704067260, 1704067440} {
		if err := d.Emit(Message{Type: "fping", Source: "p", TS: timestamp, Data: []map[string]any{
			{"host": "h", "cnt": 3, "data": []float64{1, 2, 8}, "min": 1.0, "max": 8.0, "avg": 3.0, "median": 2.0, "loss": 0.0},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/targets", nil))
	body, _ := io.ReadAll(response.Body)
	for _, want := range []string{`data-scale-fraction="0.75">6`, `style="left: 25.000%"`, `datetime="2024-01-01T00:01:00Z"`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/group?source=p&group=targets", nil))
	for _, want := range []string{`data-scale-fraction="0.75">6`, `style="left: 25.000%"`, `datetime="2024-01-01T00:01:00Z"`, `cx="75.00"`} {
		if !strings.Contains(response.Body.String(), want) {
			t.Errorf("group detail missing %q in %s", want, response.Body)
		}
	}
}
