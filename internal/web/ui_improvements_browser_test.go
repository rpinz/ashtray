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
	"sync/atomic"
	"testing"
	"time"
)

func TestBrowserOverviewGraphAndDragZoom(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test browser interaction")
	}
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	var zoomEnd atomic.Int64
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(_ context.Context, _, _, span string, end int64, _ map[string]any) (SmokeHistorySeries, error) {
		if span == "-150s" {
			zoomEnd.Store(end)
		}
		return SmokeHistorySeries{From: 1000, Until: 1400, Step: 100, Points: []SmokeHistoryPoint{
			{Loss: 0, Median: 1, Pings: []float64{1}}, {Loss: 0, Median: 2, Pings: []float64{2}},
			{Loss: 0, Median: 3, Pings: []float64{3}}, {Loss: 0, Median: 4, Pings: []float64{4}},
		}}, nil
	})
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			handler.ServeHTTP(w, r)
			return
		}
		_, _ = io.WriteString(w, `<!doctype html><link rel="stylesheet" href="/static/dashboard.css">
<script src="/static/htmx.min.js" defer></script><script src="/static/dashboard.js" defer></script>
<div data-overview hx-get="/fragments/smoke-overview?source=p&amp;group=targets" hx-trigger="load"></div><div id="history"></div>
<script>
let stage = 0;
document.body.addEventListener("htmx:afterSwap", function(event) {
  if (stage === 0 && event.detail.target.matches("[data-overview]")) {
    const link = event.detail.target.querySelector(".overview-history-link");
    const axis = event.detail.target.querySelector(".history-y-axis");
    const plot = link.getBoundingClientRect();
    document.body.dataset.graphLayout = String(plot.width > 0 && plot.left >= axis.getBoundingClientRect().right);
    stage = 1;
    setTimeout(() => link.click(), 100);
  } else if (stage === 1 && event.detail.target.id === "history") {
    stage = 2;
    const graph = document.querySelector("[data-zoom-start]");
    const rect = graph.getBoundingClientRect();
    const point = (fraction) => ({bubbles: true, isPrimary: true, pointerId: 7, button: 0, clientX: rect.left + rect.width * fraction});
    setTimeout(() => {
      graph.dispatchEvent(new PointerEvent("pointerdown", point(.75)));
      graph.dispatchEvent(new PointerEvent("pointermove", point(.25)));
      graph.dispatchEvent(new PointerEvent("pointerup", point(.25)));
    }, 100);
  } else if (stage === 2 && event.detail.target.id === "history") {
    document.body.dataset.result = document.querySelector(".history-panel").textContent.includes("Zoom window: 150 seconds") ? "ok" : "bad";
  }
});
</script>`)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=10000", "--dump-dom", server.URL)
	output, err := cmd.CombinedOutput()
	if err != nil || zoomEnd.Load() != 1325 || !strings.Contains(string(output), `data-graph-layout="true"`) ||
		!strings.Contains(string(output), `data-result="ok"`) {
		t.Fatalf("graph link or drag zoom: %v, end=%d\n%s", err, zoomEnd.Load(), output)
	}
}
