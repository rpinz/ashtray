package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestBrowserNativePresentationAndLegacyGraph(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test presentation in a browser")
	}
	d, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h", "q": "other", "live": "fallback"})
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "h", Name: "Fast", Groups: []string{"g"}},
		{Source: "q", Host: "other", Name: "Slow"},
		{Source: "r", Host: "selected", Groups: []string{"g"}},
		{Source: "r", Host: "excluded", Groups: []string{"g"}},
		{Source: "m", Host: "route", Groups: []string{"g"}},
		{Source: "s", Host: "/log", Groups: []string{"g"}},
		{Source: "live", Host: "fallback", Groups: []string{"g"}},
	})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "g", Field: "median"}, {Source: "m", Name: "g", Kind: "mtr"}, {Source: "live", Name: "g", Field: "median"},
		{Source: "s", Name: "g", GraphName: "custom", Field: "bps", Presentation: &GraphPresentation{FormatY: ".2f bps"}}})
	d.ConfigureLegacyGraphs(map[string]GroupPlot{
		"alternate": {GraphName: "alternate", Field: "other", Presentation: &GraphPresentation{FormatY: ".2f bps"}},
	})
	d.ConfigureSmokeOverviewMedianColor(&[3]byte{0x12, 0xab, 0xef})
	d.ConfigureSmokeMultihostColors([][3]byte{{0x12, 0xab, 0xef}, {0xf0, 0xe1, 0xd2}})
	d.ConfigureSmokeCaptionFormats("overview %Y", "detail %Y")
	d.ConfigureSmokeGraphColors(&[3]byte{0x12, 0x34, 0x56}, &[3]byte{0xab, 0xcd, 0xef}, &[3]byte{0xfe, 0xfc, 0xde}, false)
	d.ConfigureSmokeNoDataColor(&[3]byte{0xf0, 0xe1, 0xd2})
	d.ConfigureSmokeLossBackground(true)
	row := func(host string, value float64) map[string]any {
		return map[string]any{"host": host, "cnt": 1, "data": []float64{value}, "median": value, "min": value, "max": value, "avg": value, "loss": 0.0}
	}
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 10, Data: []map[string]any{row("h", 2)}}); err != nil {
		t.Fatal(err)
	}
	for i, value := range []float64{0.0005, 0.001, 0.002} {
		if err := d.Emit(Message{Type: "fping", Source: "live", TS: float64(i + 10), Data: []map[string]any{row("fallback", value)}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Emit(Message{Type: "fping", Source: "r", TS: 10, Data: []map[string]any{row("selected", 2), row("excluded", 20)}}); err != nil {
		t.Fatal(err)
	}
	if err := d.Emit(Message{Type: "logparse", Source: "s", TS: 10, Data: []map[string]any{{"path": "/log", "bps": 7.0, "other": 9.0}}}); err != nil {
		t.Fatal(err)
	}
	if err := d.Emit(Message{Type: "fping_mtr", Source: "m", TS: 10, Data: []map[string]any{{
		"host": "route", "hops": []string{"hop"}, "data": map[string]any{
			"hop": map[string]any{"host": "hop", "min": 1.0, "max": 2.0, "avg": 1.5, "loss": 0.25},
		},
	}}}); err != nil {
		t.Fatal(err)
	}
	if err := d.ConfigureSmokeChartHistory([]Message{{Type: "fping", Source: "q", TS: 10, Data: []map[string]any{row("other", 5)}}}); err != nil {
		t.Fatal(err)
	}
	d.ConfigureSmokeHistory(map[string]bool{"p": true, "q": true, "live": true}, func(_ context.Context, source, _, _ string, _ int64, _ map[string]any) (SmokeHistorySeries, error) {
		if source == "live" {
			return SmokeHistorySeries{}, errors.New("unavailable")
		}
		value := 2.0
		if source == "q" {
			value = 5
		}
		return SmokeHistorySeries{From: 0, Until: 20, Step: 10, UptimeAvailable: true, Points: []SmokeHistoryPoint{
			{Uptime: 0, Median: value, Loss: math.NaN(), Pings: []float64{value}}, {Uptime: 10, Median: value * 2, Loss: 0.5, Pings: []float64{value * 2}},
		}, DetailStats: &SmokeDetailStatistics{
			MedianAverage: value * 1.5, MedianMinimum: value, MedianMaximum: value * 2, MedianLast: value * 2,
			LossAverage: 50, LossMinimum: 50, LossMaximum: 50, LossLast: 50,
		}}, nil
	})
	if err := d.ConfigureSmokeComparisons([]SmokeComparisonTarget{{Source: "compare", Group: "targets", Label: "Comparison", Members: []SmokeComparisonMember{
		{Source: "p", Host: "h", Label: "Fast"}, {Source: "q", Host: "other", Label: "Slow"},
	}}}); err != nil {
		t.Fatal(err)
	}
	if err := d.ConfigureSmokeCharts([]SmokeChart{{Menu: "Median", Title: "Rankings", Sorter: "Median", Entries: 2}}); err != nil {
		t.Fatal(err)
	}

	var graphRequests atomic.Int32
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/legacy-graph-view" {
			graphRequests.Add(1)
		}
		if r.URL.Path == "/browser-legacy" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><body><script src="/graph?source=p.g&amp;config=multitarget&amp;type=multitarget&amp;targets=all&amp;fit=yes&amp;size=3000&amp;id=multitarget-1"></script><script>
setInterval(function () {
  const frame = document.querySelector("iframe#multitarget-1");
  if (frame && frame.contentDocument && frame.contentDocument.querySelector("svg[aria-label] .graph-point"))
    document.body.dataset.result = "ok";
}, 100);
</script></body>`)
			return
		}
		if r.URL.Path == "/browser-legacy-selected" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><body><script src="/graph?source=r.g&amp;targets=selected&amp;id=selected"></script><script>
setInterval(function () {
  const frame = document.querySelector("iframe#selected");
  if (!frame || !frame.contentDocument || !frame.contentDocument.querySelector("main[hx-get]") || frame.dataset.watching) return;
  frame.dataset.watching = "yes";
  frame.contentDocument.body.addEventListener("htmx:afterSwap", function () {
    const body = frame.contentDocument.body;
    if (body.querySelector(".graph-point") && body.textContent.includes("selected") && !body.textContent.includes("excluded"))
      document.body.dataset.result = "ok";
  });
}, 100);
</script></body>`)
			return
		}
		if r.URL.Path == "/browser-legacy-custom" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><body><script src="/graph?source=s.g&amp;config=alternate&amp;type=multitarget&amp;targets=all&amp;id=custom"></script><script>
setInterval(function () {
  const frame = document.querySelector("iframe#custom");
  if (!frame || !frame.contentDocument || !frame.contentDocument.querySelector("main[hx-get]") || frame.dataset.watching) return;
  frame.dataset.watching = "yes";
  frame.contentDocument.body.addEventListener("htmx:afterSwap", function () {
    const body = frame.contentDocument.body;
    if (body.querySelector(".graph-point") && body.textContent.includes("9.00bps") && !body.textContent.includes("7.00bps"))
      document.body.dataset.result = "ok";
  });
}, 100);
</script></body>`)
			return
		}
		if r.URL.Path == "/browser-legacy-mtr" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><body><script src="/graph?source=m.g&amp;type=mtr&amp;config=mtr&amp;targets=route&amp;id=route"></script><script>
setInterval(function () {
  const frame = document.querySelector("iframe#route");
  if (!frame || !frame.contentDocument || !frame.contentDocument.querySelector("main[hx-get]") || frame.dataset.watching) return;
  frame.dataset.watching = "yes";
  frame.contentDocument.body.addEventListener("htmx:afterSwap", function () {
    const body = frame.contentDocument.body;
    if (body.querySelector(".mtr-loss") && body.textContent.includes("hop") && body.textContent.includes("25.0%"))
      document.body.dataset.result = "ok";
  });
}, 100);
</script></body>`)
			return
		}
		if r.URL.Path == "/browser-legacy-smokestack" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><body><script src="/graph?source=r.g&amp;type=smokestack&amp;config=smokestack&amp;targets=selected&amp;id=stack"></script><script>
setInterval(function () {
  const frame = document.querySelector("iframe#stack");
  if (!frame || !frame.contentDocument || !frame.contentDocument.querySelector("main[hx-get]") || frame.dataset.watching) return;
  frame.dataset.watching = "yes";
  frame.contentDocument.body.addEventListener("htmx:afterSwap", function () {
    const body = frame.contentDocument.body;
    if (body.querySelector(".legacy-smokestack-layer") && body.textContent.includes("selected") && !body.textContent.includes("excluded"))
      document.body.dataset.result = "ok";
  });
}, 100);
</script></body>`)
			return
		}
		if r.URL.Path == "/browser-history" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><body><link rel="stylesheet" href="/static/dashboard.css"><script src="/static/htmx.min.js" defer></script>
<button hx-get="/smoke-history?source=p&amp;host=h" hx-target="#history">History</button>
<section id="history"></section><script>
window.addEventListener("load", function () {
  document.body.addEventListener("htmx:afterSwap", function (event) {
    const history = document.querySelector("#history");
    const row = history.querySelector('[data-history-statistic="median"]');
    const nodata = history.querySelector(".history-nodata");
    const lossbg = history.querySelector(".history-loss-background");
    const graph = history.querySelector(".smoke-graph-colors");
    const svg = graph && graph.querySelector(".history-chart > svg");
    const graphCaption = Array.from(history.querySelectorAll("caption")).find(node => node.textContent === "RRDtool graph statistics");
    if (event.detail.target === history && row && row.textContent.includes("3.00 ms") &&
        nodata && getComputedStyle(nodata).fill === "rgb(240, 225, 210)" &&
        lossbg && getComputedStyle(lossbg).fill === "rgb(255, 138, 138)" &&
        svg && getComputedStyle(svg).backgroundColor === "rgb(254, 252, 222)" &&
        getComputedStyle(svg).borderColor === "rgb(171, 205, 239)" &&
        getComputedStyle(graph.querySelector(".history-y-axis")).color === "rgb(18, 52, 86)" &&
        row.querySelector('th[scope="row"]') && history.querySelector("caption").textContent.includes("AVERAGE") && graphCaption &&
        history.textContent.includes("Median standard deviation") && history.textContent.includes("1.00 ms") &&
        history.textContent.includes("Graph time: detail "))
      document.body.dataset.result = "ok";
  });
  document.querySelector("button").click();
});
</script></body>`)
			return
		}
		if r.URL.Path == "/browser-detail-loss-colors" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><body><link rel="stylesheet" href="/static/dashboard.css">
<script src="/static/htmx.min.js" defer></script>
<section id="history" hx-get="/smoke-history?source=p&amp;host=h" hx-trigger="load"></section>
<button id="refresh" hx-get="/smoke-history?source=p&amp;host=h" hx-target="#history">Refresh</button>
<script>
document.body.addEventListener("htmx:afterSwap", function (event) {
  const history = document.querySelector("#history");
  const points = history.querySelectorAll(".smoke-median");
  const baseline = history.querySelectorAll(".history-median-base-point");
  const background = history.querySelector(".history-loss-background");
  if (event.detail.target === history && points.length === 1 && baseline.length === 2 &&
      getComputedStyle(baseline[0]).fill === "rgb(32, 32, 32)" &&
      getComputedStyle(points[0]).fill === "rgb(255, 0, 0)" &&
      background && getComputedStyle(background).fill === "rgb(255, 169, 169)" &&
      history.textContent.includes("Some loss")) {
    if (history.dataset.refreshed === "yes") document.body.dataset.result = "ok";
    else {
      history.dataset.refreshed = "yes";
      document.querySelector("#refresh").click();
    }
  }
});
</script></body>`)
			return
		}
		if r.URL.Path == "/browser-detail-uptime" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><body><link rel="stylesheet" href="/static/dashboard.css">
<script src="/static/htmx.min.js" defer></script>
<section id="history" hx-get="/smoke-history?source=p&amp;host=h" hx-trigger="load"></section>
<button id="refresh" hx-get="/smoke-history?source=p&amp;host=h" hx-target="#history">Refresh</button>
<script>
document.body.addEventListener("htmx:afterSwap", function (event) {
  const history = document.querySelector("#history");
  const backgrounds = history.querySelectorAll(".history-uptime-background");
  const graph = history.querySelector(".smoke-graph-colors");
  const svg = graph && graph.querySelector(".history-chart > svg");
  if (event.detail.target === history && backgrounds.length === 2 &&
      getComputedStyle(backgrounds[0]).fill === "rgb(255, 0, 0)" &&
      getComputedStyle(backgrounds[1]).fill === "rgb(0, 0, 255)" &&
      svg && getComputedStyle(svg).backgroundColor === "rgb(254, 252, 222)" &&
      history.querySelector(".history-nodata") && history.textContent.includes("Uptime: <short>")) {
    if (history.dataset.refreshed === "yes") document.body.dataset.result = "ok";
    else { history.dataset.refreshed = "yes"; document.querySelector("#refresh").click(); }
  }
});
</script></body>`)
			return
		}
		if r.URL.Path == "/browser-graph-borders" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><body><link rel="stylesheet" href="/static/dashboard.css">
<script src="/static/htmx.min.js" defer></script>
<section id="history" hx-get="/smoke-history?source=p&amp;host=h" hx-trigger="load"></section>
<button id="refresh" hx-get="/smoke-history?source=p&amp;host=h" hx-target="#history">Refresh</button>
<script>
document.body.addEventListener("htmx:afterSwap", function (event) {
  const history = document.querySelector("#history");
  const graph = history.querySelector(".smoke-graph-colors");
  const svg = graph && graph.querySelector(".history-chart > svg");
  const withText = location.search === "?text";
  if (event.detail.target === history && svg && getComputedStyle(svg).borderTopWidth === "0px" &&
      getComputedStyle(svg).backgroundColor === (withText ? "rgb(245, 249, 250)" : "rgba(0, 0, 0, 0)") &&
      (!withText || getComputedStyle(graph.querySelector(".history-y-axis")).color === "rgb(18, 52, 86)")) {
    if (history.dataset.refreshed === "yes") document.body.dataset.result = "ok";
    else { history.dataset.refreshed = "yes"; document.querySelector("#refresh").click(); }
  }
});
</script></body>`)
			return
		}
		if r.URL.Path == "/browser-overview" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><body><link rel="stylesheet" href="/static/dashboard.css">
<script src="/static/htmx.min.js" defer></script>
<section id="overview" hx-get="/fragments/smoke-overview?source=p&amp;group=g" hx-trigger="load"></section>
<script>
document.body.addEventListener("htmx:afterSwap", function (event) {
  const overview = document.querySelector("#overview");
  const line = overview.querySelector(".history-median-line");
  const point = overview.querySelector(".smoke-median");
  const band = overview.querySelector(".smoke-overview-band");
  const graph = overview.querySelector(".smoke-graph-colors");
  const svg = graph && graph.querySelector(".history-chart > a > svg");
  if (event.detail.target === overview && line && point && band && overview.textContent.includes("Graph time: overview ") &&
      getComputedStyle(line).stroke === "rgb(18, 171, 239)" &&
      getComputedStyle(band).fill === "rgb(18, 171, 239)" &&
      svg && getComputedStyle(svg).backgroundColor === "rgb(254, 252, 222)" &&
      getComputedStyle(svg).borderColor === "rgb(171, 205, 239)" &&
      getComputedStyle(graph.querySelector(".history-y-axis")).color === "rgb(18, 52, 86)" &&
      getComputedStyle(point).fill === "rgb(18, 171, 239)")
    document.body.dataset.result = "ok";
});
</script></body>`)
			return
		}
		if r.URL.Path == "/browser-overview-limit" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><body><script src="/static/htmx.min.js" defer></script>
<section id="overview" hx-get="/fragments/smoke-overview?source=p&amp;group=g" hx-trigger="load"></section>
<script>
document.body.addEventListener("htmx:afterSwap", function (event) {
  const overview = document.querySelector("#overview");
  if (event.detail.target === overview && overview.querySelectorAll(".smoke-median").length === 1 &&
      overview.querySelector(".smoke-median").getAttribute("cx") === "0.00" &&
      overview.textContent.includes("3.00 ms"))
    document.body.dataset.result = "ok";
});
</script></body>`)
			return
		}
		if r.URL.Path == "/browser-overview-live-limit" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><body><script src="/static/htmx.min.js" defer></script>
<section id="overview" hx-get="/fragments/smoke-overview?source=live&amp;group=g" hx-trigger="load"></section>
<script>
document.body.addEventListener("htmx:afterSwap", function (event) {
  const overview = document.querySelector("#overview");
  if (event.detail.target === overview && overview.querySelectorAll(".smoke-median").length === 2 &&
      overview.querySelectorAll(".smoke-loss").length === 3 &&
      overview.textContent.includes("RRD history unavailable"))
    document.body.dataset.result = "ok";
});
</script></body>`)
			return
		}
		if r.URL.Path == "/browser-detail-limit" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><body><script src="/static/htmx.min.js" defer></script>
<section id="history" hx-get="/smoke-history?source=p&amp;host=h" hx-trigger="load"></section>
<script>
document.body.addEventListener("htmx:afterSwap", function (event) {
  const history = document.querySelector("#history");
  const panel = history.querySelector(".history-panel");
  const clip = history.querySelector('svg[viewBox="0 5 300 85"]');
  const points = clip && clip.querySelectorAll(".smoke-median");
  if (event.detail.target === history && panel && panel.dataset.historyScale === "3" &&
      clip && getComputedStyle(clip).overflow === "hidden" && points.length === 2 &&
      Number(points[1].getAttribute("cy")) < 5 && history.textContent.includes("3.00 ms"))
    document.body.dataset.result = "ok";
});
</script></body>`)
			return
		}
		var script string
		switch r.URL.Path {
		case "/smoke-charts":
			script = `window.addEventListener("load", function () {
  const entries = Array.from(document.querySelectorAll("article ol li"));
  if (entries.length === 2 && entries[0].textContent.includes("Slow") && entries[0].textContent.includes("persisted RRD sample") &&
      entries[1].textContent.includes("Fast") && entries[0].querySelector('a[href*="source=q"]'))
    document.body.dataset.result = "ok";
});`
		case "/group":
			script = `window.addEventListener("load", function () {
  document.body.addEventListener("htmx:afterSwap", function (event) {
    const history = document.querySelector("#history");
    const lines = history.querySelectorAll("svg g polyline");
    const graph = history.querySelector(".smoke-graph-colors");
    const svg = graph && graph.querySelector(".history-chart > svg");
    if (event.detail.target === history && lines.length === 2 &&
        getComputedStyle(lines[0]).stroke === "rgb(42, 161, 152)" &&
        getComputedStyle(lines[1]).stroke === "rgb(38, 139, 210)" &&
        svg && getComputedStyle(svg).backgroundColor === "rgb(7, 54, 66)" &&
        getComputedStyle(svg).borderColor === "rgb(88, 110, 117)" &&
        getComputedStyle(graph.querySelector(".history-y-axis")).color === "rgb(147, 161, 161)" &&
        getComputedStyle(history.querySelectorAll(".chart-legend [data-graph-series]")[0]).color === getComputedStyle(lines[0]).stroke &&
        getComputedStyle(history.querySelectorAll(".chart-legend [data-graph-series]")[1]).color === getComputedStyle(lines[1]).stroke &&
        history.querySelectorAll(".chart-legend a").length === 2)
      document.body.dataset.result = "ok";
  });
  document.querySelector('a[href^="/smoke-multihost?"]').click();
});`
		}
		if script == "" {
			handler.ServeHTTP(w, r)
			return
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, r)
		if response.Code != http.StatusOK {
			w.WriteHeader(response.Code)
			_, _ = io.WriteString(w, response.Body.String())
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, strings.Replace(response.Body.String(), "</body>", "<script>"+script+"</script></body>", 1))
	}))
	defer server.Close()

	for _, tc := range []struct{ name, path string }{
		{"rankings", "/smoke-charts"},
		{"history statistics", "/browser-history"},
		{"overview median color", "/browser-overview"},
		{"overview RTT limit", "/browser-overview-limit"},
		{"live overview RTT limit", "/browser-overview-live-limit"},
		{"detail RTT limit", "/browser-detail-limit"},
		{"detail loss colors", "/browser-detail-loss-colors"},
		{"detail uptime colors", "/browser-detail-uptime"},
		{"borderless graph", "/browser-graph-borders"},
		{"borderless graph with text color", "/browser-graph-borders?text"},
		{"comparison", "/group?source=compare&group=targets"},
		{"legacy graph", "/browser-legacy"},
		{"legacy selected graph", "/browser-legacy-selected"},
		{"legacy custom graph", "/browser-legacy-custom"},
		{"legacy MTR graph", "/browser-legacy-mtr"},
		{"legacy smokestack", "/browser-legacy-smokestack"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "overview RTT limit" {
				d.ConfigureSmokeOverviewMaxRTT(0.003)
			}
			if tc.name == "live overview RTT limit" {
				d.ConfigureSmokeOverviewMaxRTT(0.000001)
			}
			if tc.name == "detail RTT limit" {
				d.ConfigureSmokeDetailMaxRTT(0.003)
			}
			if tc.name == "detail loss colors" {
				d.ConfigureSmokeLossColors([]smokeping.DetailLossColor{{Threshold: 1, Color: [3]byte{255, 0, 0}, Label: "Some loss"}})
			}
			if tc.name == "detail uptime colors" {
				d.ConfigureSmokeLossBackground(false)
				d.ConfigureSmokeUptimeColors([]smokeping.DetailUptimeColor{
					{Threshold: 10, Color: [3]byte{255, 0, 0}, Label: "<short>"},
					{Threshold: 20, Color: [3]byte{0, 0, 255}, Label: "long"},
				})
				defer d.ConfigureSmokeLossBackground(true)
			}
			if tc.name == "borderless graph" || tc.name == "borderless graph with text color" {
				var color *[3]byte
				if tc.name == "borderless graph with text color" {
					color = &[3]byte{0x12, 0x34, 0x56}
				}
				d.ConfigureSmokeGraphColors(color, nil, nil, true)
				defer d.ConfigureSmokeGraphColors(&[3]byte{0x12, 0x34, 0x56}, &[3]byte{0xab, 0xcd, 0xef}, &[3]byte{0xfe, 0xfc, 0xde}, false)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
				"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
				"--virtual-time-budget=10000", "--dump-dom", server.URL+tc.path)
			output, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(output), `data-result="ok"`) {
				t.Fatalf("browser presentation failed: %v: %s", err, output)
			}
			if tc.name == "legacy graph" && graphRequests.Load() < 2 {
				t.Fatalf("legacy graph did not refresh: %d requests", graphRequests.Load())
			}
		})
	}
}
