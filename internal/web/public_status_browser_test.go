package web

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
)

func TestBrowserPublicStatusMobileFragmentDisclosure(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test the public page in a browser")
	}

	now := time.Now()
	latency, loss := 5.0, 25.0
	status := NewPublicStatusHandler(func(context.Context) (PublicStatusPage, error) {
		return PublicStatusPage{AsOf: now, Targets: []PublicStatusTarget{{
			Alias: "Public service", Status: "healthy",
			History: []PublicStatusPoint{{Time: now, LatencyMS: &latency, LossPC: &loss}},
		}}}, nil
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/ui/") {
			ViewAssets(w, r)
			return
		}
		if r.URL.Path == "/status" {
			// Allow this test's same-origin parent to inspect the page;
			// retain the rest of the public policy.
			recorder := httptest.NewRecorder()
			status.ServeHTTP(recorder, r)
			for key, values := range recorder.Header() {
				for _, value := range values {
					if key == "Content-Security-Policy" {
						value = strings.Replace(value, "frame-ancestors 'none'", "frame-ancestors 'self'", 1)
					}
					w.Header().Add(key, value)
				}
			}
			w.WriteHeader(recorder.Code)
			_, _ = w.Write(recorder.Body.Bytes())
			return
		}
		fmt.Fprint(w, `<!doctype html><iframe id="page" style="width:390px;height:800px" src="/status"></iframe><script>
	const frame = document.getElementById("page");
	frame.onload = function () {
	  const win = frame.contentWindow, doc = frame.contentDocument;
	  const charts = doc.querySelector(".charts");
	  const visible = () => win.getComputedStyle(charts).display !== "none";
	  const axesAligned = () => [...doc.querySelectorAll(".chart-plot")].every(plot => {
	    const svg = plot.querySelector("svg").getBoundingClientRect();
	    const values = [...plot.querySelectorAll(".chart-values span")];
	    const ticks = [...plot.querySelectorAll(".chart-times span")].filter(t => win.getComputedStyle(t).display !== "none");
	    const rects = ticks.map(t => t.getBoundingClientRect());
	    const yOK = values.every((tick, i) => {
	      const r = tick.getBoundingClientRect();
	      return Math.abs(r.top + r.height / 2 - (svg.top + svg.height * i / 4)) < 2;
	    });
	    const xOK = ticks.every(tick => {
	      const r = tick.getBoundingClientRect();
	      const edge = tick.classList.contains("first") ? r.left : tick.classList.contains("last") ? r.right : (r.left + r.right) / 2;
	      return Math.abs(edge - (svg.left + svg.width * parseFloat(tick.style.left) / 100)) < 2;
	    });
	    return yOK && xOK && rects.every((r, i) => i === 0 || rects[i-1].right <= r.left + 0.1) &&
	      plot.querySelectorAll(".chart-grid line").length === 10;
	  });
	  let ok = !visible() && doc.querySelector("article").textContent.includes("healthy");
	  const show = doc.querySelector('a[href="#target-1-charts"]');
	  show.focus();
	  show.click();
	  setTimeout(() => {
	    ok = ok && visible() && doc.activeElement === charts && axesAligned();
	    const hide = doc.querySelector('a[href="#target-1-close"]');
	    hide.focus();
	    hide.click();
	    setTimeout(() => {
	      ok = ok && !visible() && doc.activeElement === show;
	      doc.querySelector('a[href="#target-1-latency"]').click();
	      setTimeout(() => {
	        ok = ok && visible() && win.location.hash === "#target-1-latency";
	        frame.style.width = "1000px";
	        win.location.hash = "";
	        setTimeout(() => { document.body.dataset.result = String(ok && visible() && axesAligned()); }, 50);
	      }, 50);
	    }, 50);
	  }, 50);
	};
	</script>`)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=5000", "--dump-dom", server.URL)
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="true"`) {
		t.Fatalf("mobile status disclosure: %v: %s", err, output)
	}
}

func TestBrowserPublicStatusWithoutJavaScript(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test the public page in a browser")
	}
	now := time.Now()
	latency, loss := 5.0, 0.0
	status := NewPublicStatusHandler(func(context.Context) (PublicStatusPage, error) {
		return PublicStatusPage{AsOf: now, Targets: []PublicStatusTarget{{
			Alias: "Public service", Status: "healthy", Partial: true,
			History: []PublicStatusPoint{{Time: now.Add(-time.Hour), LatencyMS: &latency, LossPC: &loss}},
		}}}, nil
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response := httptest.NewRecorder()
		status.ServeHTTP(response, r)
		for key, values := range response.Header() {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		if r.URL.Path == "/status" {
			w.Header().Add("Content-Security-Policy", "script-src 'none'")
		}
		w.WriteHeader(response.Code)
		_, _ = w.Write(response.Body.Bytes())
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--window-size=375,800", "--dump-dom", server.URL+"/status")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("browser: %v: %s", err, output)
	}
	body := string(output)
	if strings.Contains(body, `class="view-switcher"`) {
		t.Fatal("view switch should not be rendered when JavaScript is disabled")
	}
	for _, expected := range []string{"Public service", "healthy", "partial (up to 24 hours)",
		`aria-label="Status page index"`, `href="#target-1-latency">Latency chart</a>`,
		`href="#target-1-loss">Loss chart</a>`, `id="target-1-latency"`,
		`role="img" aria-label="Latency over the last 24 hours`, `role="img" aria-label="Loss over the last 24 hours`} {
		if !strings.Contains(body, expected) {
			t.Fatalf("browser output missing %q: %s", expected, body)
		}
	}
}
