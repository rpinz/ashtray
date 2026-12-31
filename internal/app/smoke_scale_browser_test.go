package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/web"
)

func TestBrowserComparisonSharedScale(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test HTMX with a browser")
	}
	dashboard, _ := web.NewDashboard(5)
	dashboard.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	dashboard.ConfigureSmokeHistory(map[string]bool{"p": true}, func(_ context.Context, _, _, span string, _ int64, _ map[string]any) (web.SmokeHistorySeries, error) {
		value := 10.0
		if span == "-1d" {
			value = 100
		} else if span == "-7d" {
			value = 15
		}
		reply := value
		if span == "-1h" {
			reply = 50
		}
		return web.SmokeHistorySeries{From: 1, Until: 3, Step: 1, Points: []web.SmokeHistoryPoint{
			{Loss: 0.5, Median: value, Pings: []float64{reply}},
			{Loss: 0.5, Median: value, Pings: []float64{reply}},
		}}, nil
	})
	handler := dashboard.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fixture" {
			handler.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><script src="/static/htmx.min.js" defer></script><script src="/static/dashboard.js" defer></script>
<div id="result"></div><div class="history-compare"><select data-comparison-scale><option value="independent">Independent</option><option value="shared" selected>Shared</option></select>
<div hx-get="/smoke-history?source=p&amp;host=h&amp;range=1h&amp;embedded=1&amp;index=0" hx-trigger="load" hx-swap="outerHTML"></div>
<div hx-get="/smoke-history?source=p&amp;host=h&amp;range=1d&amp;embedded=1&amp;index=1" hx-trigger="load delay:200ms" hx-swap="outerHTML"></div>
<div hx-get="/smoke-history?source=p&amp;host=h&amp;range=7d&amp;embedded=1&amp;index=2" hx-trigger="load delay:400ms" hx-swap="outerHTML"></div></div>
<script>let done = false; document.addEventListener("htmx:afterSettle", function () {
  const panels = document.querySelectorAll(".history-panel-embedded");
  if (panels.length !== 3 || done) return;
  done = true;
  setTimeout(() => {
  const select = document.querySelector("[data-comparison-scale]");
  const shared = Array.from(panels).map(p => p.querySelector("[data-scale-maximum]").textContent + ":" + p.querySelector("[data-history-latency]").getAttribute("transform")).join("|");
  const loss = panels[0].querySelector(".smoke-loss").getAttribute("height");
  document.querySelector(".history-compare").dataset.unisonTolerance = "2";
  select.dispatchEvent(new Event("change", {bubbles:true}));
  const tolerant = Array.from(panels).map(p => p.querySelector("[data-scale-maximum]").textContent).join("|");
  select.value = "independent"; select.dispatchEvent(new Event("change", {bubbles:true}));
  document.querySelector("#result").textContent = shared + ";" + loss + ";" + tolerant + ";" + Array.from(panels).map(p => p.querySelector("[data-scale-maximum]").textContent).join("|");
  }, 100);
});</script>`)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=10000", "--dump-dom", server.URL+"/fixture")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("browser: %v: %s", err, output)
	}
	want := `100:translate(0 90) scale(1 0.5) translate(0 -90)|100:translate(0 90) scale(1 1) translate(0 -90)|100:translate(0 90) scale(1 0.15) translate(0 -90);50.00;50|100|50;50|100|15`
	if !strings.Contains(string(output), want) {
		t.Fatalf("shared scale did not preserve loss or restore independent scales: %s", output)
	}
}
