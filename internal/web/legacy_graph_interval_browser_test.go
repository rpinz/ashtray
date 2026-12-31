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

func TestBrowserLegacyGraphRefreshInterval(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test HTMX refresh in a browser")
	}
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	d.ConfigureLegacyGraphs(map[string]GroupPlot{
		"custom": {GraphName: "custom", Field: "avg", LegacyIntervals: []int{1000, 3000}},
	})
	emit := func(value, ts float64) error {
		return d.Emit(Message{Type: "fping", Source: "p", TS: ts, Data: []map[string]any{
			{"host": "h", "cnt": 1, "data": []float64{value}, "min": value, "max": value, "avg": value, "loss": 0.0},
		}})
	}
	if err := emit(2, 1); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	var emitFailed atomic.Bool
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/legacy-graph-view" && r.Header.Get("HX-Request") == "true" {
			if requests.Add(1) == 1 && emit(9, 2) != nil {
				emitFailed.Store(true)
			}
		}
		if r.URL.Path != "/legacy-graph-view" || r.Header.Get("HX-Request") == "true" {
			handler.ServeHTTP(w, r)
			return
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, r)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(recorder.Code)
		script := `<script>document.body.addEventListener("htmx:afterSwap", function () {
if (document.body.textContent.includes("9.00 ms")) document.body.dataset.result = "ok";
});</script>`
		_, _ = io.WriteString(w, strings.Replace(recorder.Body.String(), "</body>", script+"</body>", 1))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=12000", "--dump-dom",
		server.URL+"/legacy-graph-view?source=p.g&targets=all&config=custom&size=1000")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="ok"`) || requests.Load() < 1 || emitFailed.Load() {
		t.Fatalf("legacy graph did not refresh: %v requests=%d emitFailed=%t\n%s", err, requests.Load(), emitFailed.Load(), output)
	}
}
