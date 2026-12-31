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

func TestBrowserHTMXPeriodicRefresh(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test HTMX refresh in a browser")
	}
	for _, tc := range []struct {
		name, path, fragment, script string
	}{
		{
			name: "dashboard and preserved history", path: "/", fragment: "/fragments/targets",
			script: `const overview = document.querySelector("[data-overview]");
let swaps = 0, historySwaps = 0, preserved = true, initialHistory = false;
document.body.addEventListener("htmx:afterSettle", function (event) {
  if (event.detail.target.id === "targets") {
    swaps++;
    preserved = preserved && document.querySelector("[data-overview]") === overview;
  }
  if (event.detail.target === overview) {
    historySwaps++;
    if (historySwaps === 1) initialHistory = overview.textContent.includes("2.00 ms");
  }
  document.body.dataset.debug = [swaps, historySwaps, preserved, initialHistory, overview.textContent.includes("7.00 ms")].join(",");
  if (swaps >= 2 && historySwaps >= 2 && preserved && initialHistory &&
      overview.querySelector('[data-history-statistic="median"]').textContent.includes("7.00 ms") &&
      document.querySelector('#targets .graph-y-axis span[title="9"]'))
    document.body.dataset.result = "ok";
});`,
		},
		{
			name: "group", path: "/group?source=q&group=targets", fragment: "/fragments/group",
			script: `let swaps = 0;
document.body.addEventListener("htmx:afterSettle", function (event) {
  if (event.detail.target.id !== "group") return;
  swaps++;
  document.body.dataset.debug = [swaps, event.detail.target.textContent.includes("9.00 ms")].join(",");
  if (swaps >= 2 && event.detail.target.textContent.includes("9.00 ms"))
    document.body.dataset.result = "ok";
});`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := NewDashboard(5)
			if err != nil {
				t.Fatal(err)
			}
			d.ConfigureTargets([]Target{
				{Source: "p", Host: "h", Groups: []string{"targets"}},
				{Source: "q", Host: "other", Groups: []string{"targets"}},
			})
			d.ConfigureGroupPlots([]GroupPlot{{Source: "p", Name: "targets", Field: "median", LegacyIntervals: []int{1000}}})
			d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
			var historyRequests atomic.Int32
			d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
				value := 2.0
				if historyRequests.Add(1) > 1 {
					value = 7
				}
				return SmokeHistorySeries{From: 0, Until: 20, Step: 10, Points: []SmokeHistoryPoint{
					{Median: value, Loss: 0, Pings: []float64{value}},
					{Median: value, Loss: 0, Pings: []float64{value}},
				}}, nil
			})
			emit := func(value, timestamp float64) error {
				return d.Emit(Message{Type: "fping", Source: "q", TS: timestamp, Data: []map[string]any{{
					"host": "other", "cnt": 1, "data": []float64{value},
					"median": value, "min": value, "max": value, "avg": value, "loss": 0.0,
				}}})
			}
			if err := emit(2, 10); err != nil {
				t.Fatal(err)
			}
			var requests atomic.Int32
			var emitError atomic.Bool
			handler := d.Handler()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == tc.fragment && requests.Add(1) == 1 {
					if err := emit(9, 20); err != nil {
						emitError.Store(true)
						http.Error(w, "failed to emit test sample", http.StatusInternalServerError)
						return
					}
				}
				if r.URL.RequestURI() != tc.path {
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
				_, _ = io.WriteString(w, strings.Replace(response.Body.String(), "</body>", "<script>"+tc.script+"</script></body>", 1))
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
				"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
				"--virtual-time-budget=70000", "--dump-dom", server.URL+tc.path)
			output, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(output), `data-result="ok"`) || emitError.Load() {
				t.Fatalf("periodic refresh failed: %v, fragment requests=%d, history requests=%d, emit error=%t\n%s",
					err, requests.Load(), historyRequests.Load(), emitError.Load(), output)
			}
			if requests.Load() < 2 || (tc.path == "/" && historyRequests.Load() < 2) {
				t.Fatalf("missing periodic requests: fragments=%d history=%d", requests.Load(), historyRequests.Load())
			}
		})
	}
}
