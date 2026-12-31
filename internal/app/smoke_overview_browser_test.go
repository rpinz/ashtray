package app

import (
	"context"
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

func TestBrowserOverviewPreservesHistoryAcrossRefresh(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test HTMX with a browser")
	}
	dashboard, _ := web.NewDashboard(5)
	dashboard.ConfigureTargets([]web.Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	dashboard.ConfigureGroupPlots([]web.GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	dashboard.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	var fetches, refreshes atomic.Int32
	dashboard.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (web.SmokeHistorySeries, error) {
		fetches.Add(1)
		return web.SmokeHistorySeries{From: 10, Until: 30, Step: 10, Points: []web.SmokeHistoryPoint{
			{Loss: 0, Median: 1, Pings: []float64{1}},
			{Loss: 0, Median: 2, Pings: []float64{2}},
		}}, nil
	})
	handler := dashboard.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fragments/targets" {
			refreshes.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=65000", "--dump-dom", server.URL)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("browser: %v: %s", err, output)
	}
	if refreshes.Load() < 2 || fetches.Load() < 2 || fetches.Load() > 3 || !strings.Contains(string(output), "Historical smoke latency distribution") {
		t.Fatalf("HTMX refreshes=%d fetches=%d; DOM: %s", refreshes.Load(), fetches.Load(), output)
	}
}
