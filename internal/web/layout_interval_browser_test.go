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

func TestBrowserIndexIndependentIntervals(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test index intervals")
	}

	d, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "h", Groups: []string{"fast"}},
		{Source: "q", Host: "h", Groups: []string{"slow"}},
	})
	d.ConfigureGroupPlots([]GroupPlot{
		{Source: "p", Name: "fast", Field: "avg", Presentation: &GraphPresentation{FormatY: "ms"}, LegacyIntervals: []int{1000}},
		{Source: "q", Name: "slow", Field: "avg", Presentation: &GraphPresentation{FormatY: "ms"}, LegacyIntervals: []int{5000}},
	})
	emit := func(source string, value, ts float64) error {
		return d.Emit(Message{Type: "fping", Source: source, TS: ts, Data: []map[string]any{{
			"host": "h", "avg": value, "min": value, "max": value, "loss": 0.0,
		}}})
	}
	for _, source := range []string{"p", "q"} {
		if err := emit(source, 2, 10); err != nil {
			t.Fatal(err)
		}
	}
	var requests atomic.Int32
	var emitFailed atomic.Bool
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fragments/targets" && requests.Add(1) == 1 {
			if emit("p", 9, 20) != nil || emit("q", 9, 20) != nil {
				emitFailed.Store(true)
			}
		}
		if r.URL.Path != "/" {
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
		script := `<script>
	const plots = document.querySelectorAll(".group-chart > div[hx-preserve]");
	const fast = plots[0], slow = plots[1];
	let fastSwaps = 0, slowSwaps = 0, parentSwaps = 0, preserved = true;
	document.body.addEventListener("htmx:afterSettle", function (event) {
	  if (event.detail.target === fast.firstElementChild) fastSwaps++;
	  if (event.detail.target === slow.firstElementChild) slowSwaps++;
	  if (event.detail.target.id === "targets") {
	    parentSwaps++;
	    const now = document.querySelectorAll(".group-chart > div[hx-preserve]");
	    preserved = preserved && now[0] === fast && now[1] === slow;
	  }
	  document.body.dataset.debug = [fastSwaps, slowSwaps, parentSwaps, preserved, slow.textContent.includes("9.00")].join(",");
	  if (fastSwaps >= 4 && slowSwaps >= 1 && parentSwaps >= 2 && preserved &&
	      fastSwaps > slowSwaps && slow.textContent.includes("9.00"))
	    document.body.dataset.result = "ok";
	});
	</script>`
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, strings.Replace(response.Body.String(), "</body>", script+"</body>", 1))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=12000", "--dump-dom", server.URL+"/")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="ok"`) || emitFailed.Load() {
		t.Fatalf("independent index refresh failed: %v, requests=%d, emit error=%t\n%s", err, requests.Load(), emitFailed.Load(), output)
	}
}

func TestBrowserCustomLayoutIndependentIntervals(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test custom layout intervals")
	}
	d, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	d.ConfigureLayout(&Layout{Rows: []LayoutRow{{Height: 50, Columns: []LayoutColumn{
		{Width: 6, Kind: "multitarget", Name: "fast", Field: "avg", RefreshInterval: 1000},
		{Width: 6, Kind: "smokestack", Name: "slow", Field: "avg", RefreshInterval: 5000},
	}}}})
	emit := func(value, ts float64) error {
		return d.Emit(Message{Type: "fping", Source: "p", TS: ts, Data: []map[string]any{{
			"host": "h", "avg": value, "min": value, "max": value, "loss": 0.0,
		}}})
	}
	if err := emit(2, 10); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	var emitFailed atomic.Bool
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fragments/group" && requests.Add(1) == 1 {
			if err := emit(9, 20); err != nil {
				emitFailed.Store(true)
			}
		}
		if r.URL.Path != "/group" {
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
		script := `<script>
const panels = document.querySelectorAll(".layout-panel");
const fast = panels[0], slow = panels[1];
let fastSwaps = 0, slowSwaps = 0, parentSwaps = 0, preserved = true;
document.body.addEventListener("htmx:afterSettle", function (event) {
  if (event.detail.target === fast.firstElementChild) fastSwaps++;
  if (event.detail.target === slow.firstElementChild) slowSwaps++;
  if (event.detail.target.id === "group") {
    parentSwaps++;
    const now = document.querySelectorAll(".layout-panel");
    preserved = preserved && now[0] === fast && now[1] === slow;
  }
  document.body.dataset.debug = [fastSwaps, slowSwaps, parentSwaps, preserved, slow.textContent.includes("9.00")].join(",");
  if (fastSwaps >= 4 && slowSwaps >= 1 && parentSwaps >= 2 && preserved &&
      fastSwaps > slowSwaps && slow.textContent.includes("9.00"))
    document.body.dataset.result = "ok";
});
</script>`
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, strings.Replace(response.Body.String(), "</body>", script+"</body>", 1))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=12000", "--dump-dom", server.URL+"/group?source=p&group=g")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="ok"`) || emitFailed.Load() {
		t.Fatalf("independent refresh failed: %v, requests=%d, emit error=%t\n%s", err, requests.Load(), emitFailed.Load(), output)
	}
}
