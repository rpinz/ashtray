package app

import (
	"context"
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

func TestBrowserSmokeRefresh(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test HTMX with a browser")
	}
	dashboard, err := web.NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.ConfigureLayout(&web.Layout{IndexColumns: 1, IndexRows: 1, Rows: []web.LayoutRow{
		{Height: 50, Columns: []web.LayoutColumn{{Width: 12, Kind: "smoke"}}},
	}})
	dashboard.ConfigureTargets([]web.Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	if err := dashboard.Emit(web.Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{
		{"host": "h", "cnt": 3, "data": []float64{1, 2, 4}, "min": 1.0, "max": 4.0, "avg": 7.0 / 3, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	handler := dashboard.Handler()
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fragments/group" {
			once.Do(func() {
				if err := dashboard.Emit(web.Message{Type: "fping", Source: "p", TS: 2, Data: []map[string]any{
					{"host": "h", "cnt": 3, "data": []float64{}, "loss": 1.0},
				}}); err != nil {
					t.Errorf("emit loss: %v", err)
				}
			})
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=10000", "--dump-dom", server.URL+"/group?source=p&group=g")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("browser: %v: %s", err, output)
	}
	dom := string(output)
	if !strings.Contains(dom, `class="smoke-layer"`) || !strings.Contains(dom, `class="smoke-median"`) ||
		!strings.Contains(dom, `class="smoke-loss" x="298.00" y="92" width="2" height="8.00"`) {
		t.Fatalf("HTMX did not refresh smoke and loss: %s", dom)
	}
}
