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
	"testing"
	"time"
)

func TestBrowserMobileNavigationSurvivesRefresh(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test browser navigation")
	}

	d, _ := NewDashboard(5)
	d.ConfigureTargetTree([]TargetNode{
		{Source: "p", Group: "targets", Label: "Target"},
		{HierarchyHeader: true, Hierarchy: "other", Label: "Other"},
		{Source: "p", Group: "targets", Label: "Target", Hierarchy: "other", Alternate: true},
	})
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			handler.ServeHTTP(w, r)
			return
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, r)
		script := `<script>
window.addEventListener("load", function () {
  const nav = document.getElementById("target-navigation");
  document.body.dataset.initiallyClosed = String(!nav.open);
  nav.open = true;
  nav.querySelector("select").value = "other";
  nav.querySelector(".target-tree a").focus();
  document.body.addEventListener("htmx:afterSettle", function () {
    setTimeout(function () {
      const current = document.getElementById("target-navigation");
      if (current !== nav && current.open && current.querySelector("select").value === "other" &&
          document.activeElement === current.querySelector(".target-tree a"))
        document.body.dataset.result = "ok";
    }, 0);
  });
});
</script>`
		_, _ = io.WriteString(w, strings.Replace(response.Body.String(), "</body>", script+"</body>", 1))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--window-size=500,800", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=36000", "--dump-dom", server.URL)
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-initially-closed="true"`) ||
		!strings.Contains(string(output), `data-result="ok"`) {
		t.Fatalf("mobile navigation refresh: %v\n%s", err, output)
	}
}

func TestBrowserNavigationWithoutJavaScript(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test browser navigation")
	}
	d, _ := NewDashboard(5)
	d.ConfigureTargetTree([]TargetNode{{Source: "p", Group: "targets", Label: "Target"}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "host"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 90, Until: 110, Step: 10, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "script-src 'none'")
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--window-size=500,800",
		"--user-data-dir="+filepath.Join(t.TempDir(), "chrome"), "--dump-dom", server.URL+"/smoke-history?source=p&host=host")
	output, err := cmd.CombinedOutput()
	body := string(output)
	if err != nil || !strings.Contains(body, `<details class="sidebar" id="target-navigation" open`) ||
		!strings.Contains(body, `href="/group?source=p&amp;group=targets"`) ||
		!strings.Contains(body, `aria-label="History range"`) ||
		!strings.Contains(body, `href="/ui/view.css"`) || strings.Contains(body, `class="view-switcher"`) {
		t.Fatalf("no-JavaScript navigation: %v\n%s", err, output)
	}
}
