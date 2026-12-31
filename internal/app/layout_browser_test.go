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
	"sync"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/web"
)

func TestBrowserLayoutRefresh(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test HTMX with a browser")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "layouts.yml")
	content := func(title, grid string) []byte {
		return []byte(fmt.Sprintf(`layouts:
  index: {type: index, title: %q, grid: %s, graph: {config: multitarget, fit: "yes", targets: all}}
`, title, grid))
	}
	if err := os.WriteFile(path, content("Before", "2x2"), 0600); err != nil {
		t.Fatal(err)
	}
	apps := map[string]any{"graphsrv": map[string]any{
		"layout_config_file": path,
		"graphs":             map[string]any{"multitarget": map[string]any{"type": "multitarget"}},
	}}
	layout, err := dashboardLayout(apps)
	if err != nil {
		t.Fatal(err)
	}
	dashboard, err := web.NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.ConfigureLayout(layout)
	dashboard.ConfigureTargets([]web.Target{{Source: "logs", Host: "/log", Groups: []string{"service"}}})
	dashboard.ConfigureGroupPlots([]web.GroupPlot{{Source: "logs", Name: "service", Field: "bps",
		Presentation: &web.GraphPresentation{FormatY: ".2f bps", HasPopover: true, Popover: []web.GraphField{
			{Field: "bps", Label: "rate", Formatter: ".2f bps"},
		}},
	}})
	if err := dashboard.Emit(web.Message{Type: "logparse", Source: "logs", TS: 42, Data: []map[string]any{
		{"path": "/log", "bps": 2.0},
	}}); err != nil {
		t.Fatal(err)
	}
	handler := (&layoutController{dashboard: dashboard, reloader: newLayoutReloader(apps)}).handler()
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fragments/targets" {
			once.Do(func() {
				if err := os.WriteFile(path, content("After", "4x2"), 0600); err != nil {
					t.Errorf("update layout: %v", err)
				}
			})
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(dir, "chrome"),
		"--virtual-time-budget=10000", "--dump-dom", server.URL)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("browser: %v: %s", err, output)
	}
	dom := string(output)
	if !strings.Contains(dom, `<h1 id="dashboard-title">After</h1>`) ||
		!strings.Contains(dom, `<title>After - Ashtray</title>`) ||
		!strings.Contains(dom, `--group-columns: 4`) || !strings.Contains(dom, `<title>rate: 2.00bps</title>`) {
		t.Fatalf("HTMX did not update layout and title: %s", dom)
	}
}
