package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBrowserSolarizedConfiguredOverviewRefresh(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test configured overview colors in a browser")
	}
	dashboard, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	dashboard.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	dashboard.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	dashboard.ConfigureSmokeGraphColors(&[3]byte{0x20, 0x20, 0x20}, &[3]byte{0x9a, 0xa7, 0xb2}, &[3]byte{0xf7, 0xfa, 0xfc}, false)
	dashboard.ConfigureSmokeOverviewMedianColor(&[3]byte{0x28, 0x78, 0xc8})
	dashboard.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 1, Until: 3, Step: 1, Points: []SmokeHistoryPoint{
			{Loss: 0, Median: 1, Pings: []float64{1, 2}},
			{Loss: 0, Median: 2, Pings: []float64{2, 3}},
		}}, nil
	})
	if err := dashboard.Emit(Message{Type: "fping", Source: "p", TS: 2, Data: []map[string]any{{
		"host": "h", "cnt": 2, "data": []float64{1, 2}, "avg": 1.5, "min": 1.0, "max": 2.0, "median": 1.5, "loss": 0.0,
	}}}); err != nil {
		t.Fatal(err)
	}
	dash := dashboard.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			dash.ServeHTTP(w, r)
			return
		}
		response := httptest.NewRecorder()
		dash.ServeHTTP(response, r)
		script := `<script>
const initialGraph = document.querySelector("[data-overview] .smoke-graph-colors");
const initialSVG = initialGraph && initialGraph.querySelector("svg");
const initialMedian = initialGraph && initialGraph.querySelector(".smoke-median");
const initialThemed = initialSVG && initialMedian &&
  getComputedStyle(initialSVG).backgroundColor === "rgb(7, 54, 66)" &&
  getComputedStyle(initialMedian).fill === "rgb(38, 139, 210)";
window.addEventListener("load", async function () {
  if (!initialThemed) { document.body.dataset.result = "initial"; return; }
  const slot = document.querySelector("[data-overview]");
  if (!slot) { document.body.dataset.result = "missing-overview"; return; }
  await htmx.ajax("GET", slot.getAttribute("hx-get"), {target: slot, swap: "innerHTML"});
  const graph = slot.querySelector(".smoke-graph-colors");
  const svg = graph && graph.querySelector("svg");
  const axis = graph && graph.querySelector(".history-y-axis");
  const median = graph && graph.querySelector(".smoke-median");
  const line = graph && graph.querySelector(".history-median-line");
  const band = graph && graph.querySelector(".smoke-overview-band");
  if (!svg || !axis || !median || !line || !band) { document.body.dataset.result = "missing-graph"; return; }
  const style = node => getComputedStyle(node);
  const footer = slot.querySelector(".overview-graph-footer");
  const details = footer && footer.querySelector("details");
  const legend = footer && footer.querySelector(".chart-legend");
  const history = footer && footer.querySelector(".source a");
  const summary = details && details.querySelector("summary");
  const statistics = details && details.querySelector(".overview-rrd-statistics");
  const hint = statistics && statistics.querySelector(".table-scroll-hint");
  if (!details || !legend || !history || !summary || !hint ||
      style(hint).display !== "none") { document.body.dataset.result = "modern-footer"; return; }
  const aligned = () => {
    const l = legend.getBoundingClientRect(), h = history.parentElement.getBoundingClientRect(), s = summary.getBoundingClientRect();
    return h.left >= l.right && s.left > h.right && Math.abs(l.top - h.top) < 2 && Math.abs(l.top - s.top) < 2;
  };
  const matches = (background, border, text) => style(svg).backgroundColor === background &&
    style(svg).borderColor === border && style(axis).color === text &&
    style(median).fill === "rgb(38, 139, 210)" && style(line).stroke === "rgb(38, 139, 210)" &&
    style(band).fill === "rgb(38, 139, 210)";
  if (!matches("rgb(7, 54, 66)", "rgb(88, 110, 117)", "rgb(147, 161, 161)")) {
    document.body.dataset.result = "modern"; return;
  }
  document.querySelector('[data-view-choice="legacy"]').click();
  if (details.open || !aligned()) { document.body.dataset.result = "legacy-footer"; return; }
  summary.click();
  if (!details.open || !aligned() || style(hint).display === "none" ||
      statistics.getBoundingClientRect().top < summary.getBoundingClientRect().bottom ||
      statistics.getBoundingClientRect().width < footer.getBoundingClientRect().width - 1) {
    document.body.dataset.result = "legacy-statistics"; return;
  }
  if (!matches("rgb(7, 54, 66)", "rgb(88, 110, 117)", "rgb(147, 161, 161)")) { document.body.dataset.result = "legacy-dark"; return; }
  document.querySelector('[data-theme-choice="light"]').click();
  if (!aligned()) { document.body.dataset.result = "legacy-light-footer"; return; }
  if (!matches("rgb(253, 246, 227)", "rgb(147, 161, 161)", "rgb(88, 110, 117)")) { document.body.dataset.result = "legacy-light"; return; }
  document.querySelector('[data-view-choice="modern"]').click();
  if (!details.open || style(hint).display !== "none" || style(summary).display !== "none") {
    document.body.dataset.result = "modern-light-footer"; return;
  }
  document.body.dataset.result = matches("rgb(253, 246, 227)", "rgb(147, 161, 161)", "rgb(88, 110, 117)") ? "ok" : "modern-light";
});
</script>`
		_, _ = io.WriteString(w, strings.Replace(response.Body.String(), "</body>", script+"</body>", 1))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--window-size=1280,900", "--virtual-time-budget=5000", "--dump-dom", server.URL)
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="ok"`) {
		t.Fatalf("configured overview: %v\n%s", err, output)
	}
}
