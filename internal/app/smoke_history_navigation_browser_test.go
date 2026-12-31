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
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/web"
)

func TestBrowserHistoryNavigationAndKeyboardInspection(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test HTMX with a browser")
	}
	dashboard, _ := web.NewDashboard(5)
	dashboard.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	var initial, previous atomic.Int64
	dashboard.ConfigureSmokeHistory(map[string]bool{"p": true}, func(_ context.Context, _, _, _ string, until int64, _ map[string]any) (web.SmokeHistorySeries, error) {
		if until == 0 {
			initial.Add(1)
		} else {
			previous.Store(until)
		}
		return web.SmokeHistorySeries{From: 90, Until: 110, Step: 10, Points: []web.SmokeHistoryPoint{
			{Loss: 0.25, Median: 3, Pings: []float64{3}},
			{Loss: 1, Median: 4, Pings: []float64{4}},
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
<div id="result"></div><div id="history" hx-get="/smoke-history?source=p&amp;host=h" hx-trigger="load"></div>
<script>let stage = 0;
document.addEventListener("htmx:afterSwap", function (event) {
  if (event.detail.target.id !== "history") return;
  const result = document.getElementById("result");
  if (stage === 0) {
    stage = 1;
    const graph = document.querySelector("[data-history-inspect]");
    graph.querySelectorAll("[data-inspect-point]")[1].dispatchEvent(new PointerEvent("pointerover", {bubbles: true}));
    result.textContent = document.querySelector("[data-history-inspection]").textContent + " | ";
    graph.focus();
    graph.dispatchEvent(new KeyboardEvent("keydown", {key: "Home", bubbles: true}));
    result.textContent += document.querySelector("[data-history-inspection]").textContent;
    setTimeout(() => Array.from(document.querySelectorAll("a")).find(a => a.textContent === "Previous window").click(), 100);
  } else if (stage === 1) {
    stage = 2;
    result.textContent += " | " + (document.querySelector('a[href*="until="]') ? "navigated" : "missing navigation");
    setTimeout(() => Array.from(document.querySelectorAll("a")).find(a => a.textContent === "Zoom in").click(), 100);
  } else if (stage === 2) {
    stage = 3;
    result.textContent += " | " + (document.querySelector(".history-panel").textContent.includes("Zoom window: 1800 seconds") ? "zoomed" : "missing zoom");
  }
});
</script>`)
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
	dom := string(output)
	if initial.Load() != 1 || previous.Load() < time.Now().Unix()-4600 || previous.Load() > time.Now().Unix()-4400 ||
		!strings.Contains(dom, `1970-01-01T00:01:50Z UTC - median 4.00 ms, loss 100.0% | 1970-01-01T00:01:40Z UTC - median 3.00 ms, loss 25.0% | navigated | zoomed`) {
		t.Fatalf("initial=%d previous=%d DOM: %s", initial.Load(), previous.Load(), dom)
	}
}
