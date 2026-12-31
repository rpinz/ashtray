package web

import (
	"context"
	"fmt"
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

func TestBrowserLegacyOpensMultiRangeHistory(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test legacy history in a browser")
	}
	dashboard, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.ConfigureTargetTree([]TargetNode{{Source: "p", Group: "targets", Label: "Example target"}})
	dashboard.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	dashboard.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	dashboard.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	dashboard.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 90, Until: 110, Step: 10, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	if err := dashboard.Emit(Message{Type: "fping", Source: "p", TS: 100, Data: []map[string]any{{
		"host": "h", "avg": 1.0, "min": 1.0, "max": 1.0, "median": 1.0, "loss": 0.0,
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
	window.addEventListener("load", function () {
	  const graph = document.querySelector("a[data-legacy-history]");
	  const nav = document.querySelector(".legacy-target-link");
	  if (!graph || !nav) { document.body.dataset.result = "missing-links"; return; }
	  const original = graph.getAttribute("href");
	  document.querySelector('[data-view-choice="legacy"]').click();
	  if (getComputedStyle(document.querySelector(".legacy-page-heading")).display === "none" ||
	      getComputedStyle(nav).display === "none" || !nav.href.includes("compare=1") ||
	      !graph.href.includes("compare=1") || getComputedStyle(document.querySelector(".legacy-group-link")).display === "none") {
	    document.body.dataset.result = "legacy-shell"; return;
	  }
	  document.body.addEventListener("htmx:afterSettle", function (event) {
	    if (event.detail.target.id !== "history") return;
	    const comparison = document.querySelector("#history .history-compare");
	    if (!comparison || getComputedStyle(document.querySelector("#targets").parentElement).display !== "none" ||
	        getComputedStyle(comparison.querySelector(".history-compare-grid")).gridTemplateColumns.split(" ").length !== 1) {
	      document.body.dataset.result = "comparison"; return;
	    }
	    setTimeout(function () {
	      if (!comparison.querySelector(".history-panel-embedded svg")) { document.body.dataset.result = "missing-graph"; return; }
	      const details = comparison.querySelector(".history-panel-embedded details.view-details");
	      if (!details || details.open || getComputedStyle(details.querySelector("summary")).display === "none") {
	        document.body.dataset.result = "legacy-statistics"; return;
	      }
	      details.querySelector("summary").click();
	      if (!details.open) { document.body.dataset.result = "open-statistics"; return; }
	      document.querySelector('[data-view-choice="modern"]').click();
	      document.body.dataset.result = document.querySelector("a[data-legacy-history]").getAttribute("href") === original &&
	        getComputedStyle(document.querySelector("#targets").parentElement).display !== "none" && details.open &&
	        getComputedStyle(details.querySelector("summary")).display === "none" ? "ok" : "modern";
	    }, 1000);
	  });
	  graph.click();
	});
	</script>`
		_, _ = io.WriteString(w, strings.Replace(response.Body.String(), "</body>", script+"</body>", 1))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=5000", "--dump-dom", server.URL)
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="ok"`) {
		t.Fatalf("legacy history: %v\n%s", err, output)
	}
}

func TestBrowserLegacyUsesSmokePingLayout(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test legacy layout in a browser")
	}

	dashboard, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.ConfigureTargetTree([]TargetNode{{Source: "p", Group: "targets", Label: "Example target"}})
	dash := dashboard.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/test" {
			dash.ServeHTTP(w, r)
			return
		}
		fmt.Fprint(w, `<!doctype html><iframe id="page" style="width:1200px;height:800px"></iframe><script>
localStorage.removeItem("ashtray-ui-view");
localStorage.removeItem("ashtray-ui-theme");
const frame = document.getElementById("page");
frame.onload = function () {
  const win = frame.contentWindow, doc = frame.contentDocument;
  const nav = doc.querySelector("#target-navigation");
  const targets = doc.querySelector("#targets");
  const style = node => win.getComputedStyle(node);
  const grid = doc.querySelector(".group-grid");
  grid.style.setProperty("--group-columns", "3");
  for (let i = 0; i < 3; i++) {
    const card = doc.createElement("article");
    card.className = "group-chart";
    card.textContent = "Graph " + i;
    grid.appendChild(card);
  }
  const modernCardWidth = grid.firstElementChild.getBoundingClientRect().width;
  const refresh = doc.createElement("div");
  refresh.id = "overview-test";
  refresh.dataset.overview = "";
  refresh.innerHTML = '<details class="view-details" open><summary>Statistics</summary>Data</details>';
  doc.body.appendChild(refresh);
  const graph = doc.createElementNS("http://www.w3.org/2000/svg", "svg");
  doc.body.appendChild(graph);
  if (!nav || !targets || style(nav).position === "fixed" ||
      style(doc.body).backgroundColor !== "rgb(0, 43, 54)" ||
      style(graph).backgroundColor !== "rgb(7, 54, 66)") { document.body.dataset.result = "modern"; return; }
  doc.querySelector('[data-view-choice="legacy"]').click();
  const sidebar = nav.getBoundingClientRect(), content = targets.getBoundingClientRect();
  if (style(nav).position !== "fixed" || sidebar.left !== 0 || sidebar.width !== 260 ||
      content.left < sidebar.right || style(doc.querySelector(".dashboard-workspace")).display !== "block" ||
      style(doc.body).backgroundColor !== "rgb(0, 43, 54)" ||
      style(graph).backgroundColor !== "rgb(7, 54, 66)" ||
      style(nav).backgroundColor !== "rgb(7, 54, 66)" ||
      grid.firstElementChild.getBoundingClientRect().width < modernCardWidth * 1.25 ||
      style(doc.querySelector(".legacy-page-heading")).display === "none" ||
      style(doc.querySelector(".legacy-sidebar-brand")).display === "none" ||
      style(doc.querySelector(".site-header .brand")).display !== "none" ||
      !nav.textContent.includes("Example target")) { document.body.dataset.result = "desktop-dark"; return; }
  doc.querySelector('[data-theme-choice="light"]').click();
  if (style(nav).position !== "fixed" ||
      style(doc.body).backgroundColor !== "rgb(253, 246, 227)" ||
      style(graph).backgroundColor !== "rgb(253, 246, 227)" ||
      style(nav).backgroundColor !== "rgb(238, 232, 213)" ||
      style(doc.querySelector(".group-chart")).backgroundColor !== "rgb(253, 246, 227)") { document.body.dataset.result = "desktop-light"; return; }
  const details = refresh.querySelector("details");
  doc.body.dispatchEvent(new win.CustomEvent("htmx:afterSettle", {bubbles: true}));
  if (details.open) { document.body.dataset.result = "legacy-overview-statistics"; return; }
  details.open = true;
  doc.body.dispatchEvent(new win.CustomEvent("htmx:beforeSwap", {bubbles: true, detail: {target: refresh}}));
  refresh.innerHTML = '<details class="view-details" open><summary>Statistics</summary>Updated data</details>';
  doc.body.dispatchEvent(new win.CustomEvent("htmx:afterSettle", {bubbles: true}));
  if (!refresh.querySelector("details").open) { document.body.dataset.result = "statistics-refresh"; return; }
  frame.style.width = "390px";
  setTimeout(function () {
    if (style(nav).position === "fixed" || style(nav.querySelector("summary")).display === "none" ||
        doc.documentElement.scrollWidth > doc.documentElement.clientWidth) { document.body.dataset.result = "mobile"; return; }
    nav.open = true;
    nav.querySelector("summary").click();
    if (nav.open) { document.body.dataset.result = "mobile-toggle"; return; }
    nav.querySelector("summary").click();
    if (!nav.open || !nav.querySelector(".target-tree a")) { document.body.dataset.result = "mobile-targets"; return; }
    nav.querySelector("summary").click();
    frame.style.width = "1200px";
    setTimeout(function () {
      win.dispatchEvent(new win.Event("resize"));
      if (!nav.open || style(nav).position !== "fixed") { document.body.dataset.result = "desktop-resize"; return; }
      doc.querySelector('[data-view-choice="modern"]').click();
      if (style(nav).position === "fixed" || style(doc.body).backgroundColor !== "rgb(253, 246, 227)") { document.body.dataset.result = "modern-light"; return; }
      doc.querySelector('[data-theme-choice="dark"]').click();
      document.body.dataset.result = style(nav).position !== "fixed" &&
        style(doc.body).backgroundColor === "rgb(0, 43, 54)" ? "ok" : "modern-restore";
    }, 500);
  }, 500);
};
frame.src = "/";
</script>`)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=5000", "--dump-dom", server.URL+"/test")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="ok"`) {
		t.Fatalf("legacy layout: %v\n%s", err, output)
	}
}

func TestBrowserModernContextHelp(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test context help in a browser")
	}
	dashboard, err := NewDashboard(5)
	if err != nil {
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
window.addEventListener("load", function () {
  const original = document.querySelector(".context-help");
  if (!original) { document.body.dataset.result = "missing-help"; return; }
  const help = original.cloneNode(true);
  document.body.appendChild(help);
  const button = help.querySelector("button"), text = help.querySelector(".context-help-text");
  const visible = () => getComputedStyle(text).visibility === "visible";
  if (visible() || button.getAttribute("aria-label") !== text.textContent) {
    document.body.dataset.result = "default"; return;
  }
  button.focus();
  if (!visible()) { document.body.dataset.result = "focus"; return; }
  const bounds = text.getBoundingClientRect();
  if (bounds.left < 0 || bounds.right > innerWidth) { document.body.dataset.result = "bounds"; return; }
  button.dispatchEvent(new KeyboardEvent("keydown", {key: "Escape", bubbles: true}));
  if (visible()) { document.body.dataset.result = "escape"; return; }
  button.blur();
  button.click();
  if (!visible()) { document.body.dataset.result = "click"; return; }
  document.body.click();
  if (visible()) { document.body.dataset.result = "outside"; return; }
  document.querySelector('[data-view-choice="legacy"]').click();
  if (getComputedStyle(button).display !== "none" || !visible()) {
    document.body.dataset.result = "legacy"; return;
  }
  document.querySelector('[data-view-choice="modern"]').click();
  document.body.dataset.result = getComputedStyle(button).display !== "none" && !visible() ? "ok" : "modern";
});
</script>`
		_, _ = io.WriteString(w, strings.Replace(response.Body.String(), "</body>", script+"</body>", 1))
	}))
	defer server.Close()
	for _, size := range []string{"1280,900", "390,800"} {
		t.Run(size, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
				"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
				"--window-size="+size, "--virtual-time-budget=3000", "--dump-dom", server.URL)
			output, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(output), `data-result="ok"`) {
				t.Fatalf("modern context help: %v\n%s", err, output)
			}
		})
	}
}

func TestBrowserSolarizedGraphColors(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test graph colors in a browser")
	}

	dashboard, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	dash := dashboard.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/test-colors" {
			dash.ServeHTTP(w, r)
			return
		}
		fmt.Fprint(w, `<!doctype html><html data-view="modern"><head>
<link rel="stylesheet" href="/static/dashboard.css"><link rel="stylesheet" href="/ui/view.css"></head><body>
<div class="overview-history-plot"><svg><g class="graph-grid"><line id="grid"></line></g>
<g style="--target-color: #12abef" data-graph-series="1"><polyline id="custom-series"></polyline></g>
<polyline id="default-series"></polyline><circle class="smoke-median" id="median"></circle>
<circle class="smoke-median" id="custom-median" style="fill: #12abef"></circle>
<polyline class="history-median-line" id="custom-overview-line" style="stroke: #2878c8"></polyline>
<polygon class="smoke-overview-band" id="custom-overview-band" style="fill: #2878c8"></polygon>
<line class="smoke-layer" id="smoke"></line><rect class="smoke-loss" id="loss"></rect>
<rect class="history-loss-background" id="default-shade" style="fill: #ff8a8a" data-default-shade="#ff8a8a"></rect>
<rect class="history-loss-background" id="custom-shade" style="fill: #ff8a8a" data-graph-loss="3"></rect></svg></div>
<span class="chart-legend"><span id="custom-series-legend" style="color: #12abef" data-graph-series="1">series</span></span>
<span class="legend-swatch" id="shade-legend" style="background-color: #ff8a8a" data-default-shade="#ff8a8a"></span>
<div class="smoke-graph-colors has-text-color has-border-color has-background-color" style="--smoke-text: #123456; --smoke-border: #abcdef; --smoke-background: #fefcde">
<span class="history-y-axis" id="custom-axis"></span><div class="history-chart"><svg id="custom-graph"></svg></div></div>
<svg><circle class="smoke-median" id="custom-loss" style="fill: #ff0000" data-graph-loss="3"></circle>
<rect class="history-uptime-background" id="custom-uptime" style="fill: #ffd3d3" data-graph-series="1"></rect>
<rect class="history-loss-missing" id="custom-missing" style="fill: #123456"></rect></svg>
<span class="legend-swatch" id="custom-loss-legend" style="background-color: #ff0000" data-graph-loss="3"></span>
<span class="legend-swatch" id="custom-uptime-legend" style="background-color: #ffd3d3" data-graph-series="1"></span>
<script>
const style = id => getComputedStyle(document.getElementById(id));
const check = (condition, name) => { if (!condition) throw Error(name); };
try {
  check(style("grid").stroke === "rgb(88, 110, 117)", "modern-grid");
  check(style("default-series").stroke === "rgb(42, 161, 152)", "default-series");
  check(style("custom-series").stroke === "rgb(38, 139, 210)" &&
        style("custom-series-legend").color === style("custom-series").stroke, "custom-series");
  check(style("median").fill === "rgb(38, 139, 210)" && style("custom-median").fill === "rgb(38, 139, 210)" &&
        style("custom-overview-line").stroke === "rgb(38, 139, 210)" &&
        style("custom-overview-band").fill === "rgb(38, 139, 210)", "medians");
  check(style("smoke").stroke === "rgb(131, 148, 150)" && style("loss").fill === "rgb(220, 50, 47)", "smoke-loss");
  check(style("custom-axis").color === "rgb(147, 161, 161)" &&
        style("custom-graph").borderColor === "rgb(88, 110, 117)" &&
        style("custom-graph").backgroundColor === "rgb(7, 54, 66)", "custom-graph");
  const darkShade = style("default-shade").fill;
  check(darkShade !== "rgb(255, 138, 138)" && style("custom-shade").fill !== "rgb(255, 138, 138)" &&
        darkShade === style("shade-legend").backgroundColor, "dark-shading");
  check(style("custom-loss").fill === "rgb(220, 50, 47)" &&
        style("custom-loss-legend").backgroundColor === style("custom-loss").fill &&
        style("custom-uptime").fill === style("custom-uptime-legend").backgroundColor &&
        style("custom-missing").fill === "rgb(88, 110, 117)", "custom-shading");
  document.documentElement.dataset.view = "legacy";
  check(style("grid").stroke === "rgb(88, 110, 117)" && style("custom-graph").backgroundColor === "rgb(7, 54, 66)", "legacy-dark");
  document.documentElement.dataset.theme = "light";
  check(style("grid").stroke === "rgb(147, 161, 161)" &&
        style("smoke").stroke === "rgb(101, 123, 131)" &&
        style("default-shade").fill !== darkShade &&
        style("default-shade").fill === style("shade-legend").backgroundColor, "legacy");
  check(style("custom-series").stroke === "rgb(38, 139, 210)" &&
        style("custom-shade").fill !== "rgb(255, 138, 138)" &&
        style("custom-axis").color === "rgb(88, 110, 117)" &&
        style("custom-graph").borderColor === "rgb(147, 161, 161)" &&
        style("custom-graph").backgroundColor === "rgb(253, 246, 227)", "legacy-custom");
  document.documentElement.dataset.view = "modern";
  check(style("grid").stroke === "rgb(147, 161, 161)" &&
        style("custom-graph").backgroundColor === "rgb(253, 246, 227)", "modern-light");
  document.body.dataset.result = "ok";
} catch (error) { document.body.dataset.result = error.message; }
</script></body></html>`)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=3000", "--dump-dom", server.URL+"/test-colors")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="ok"`) {
		t.Fatalf("solarized graph colors: %v\n%s", err, output)
	}
}
