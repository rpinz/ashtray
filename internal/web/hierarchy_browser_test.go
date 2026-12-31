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

func TestBrowserAlternateHierarchySelectionAndRefresh(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test HTMX with a browser")
	}
	d, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	d.ConfigureTargetTree([]TargetNode{
		{Label: "Primary target", Source: "primary", Group: "targets"},
		{Label: "Owner", Hierarchy: "owner", HierarchyHeader: true, Alternate: true},
		{Label: "Alternate target", Source: "alternate", Group: "targets", Hierarchy: "owner", Alternate: true},
	})
	handler := d.Handler()
	var refreshes, searches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			if r.URL.Query().Get("hierarchy") == "owner" && r.Header.Get("HX-Request") == "true" {
				if r.URL.Path == "/fragments/targets" {
					refreshes.Add(1)
				} else if r.URL.Path == "/target-search" {
					searches.Add(1)
				}
			}
			handler.ServeHTTP(w, r)
			return
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, r)
		body := strings.Replace(response.Body.String(), "</body>", `<script>
window.addEventListener("load", function () {
  if (!new URLSearchParams(location.search).has("hierarchy")) {
    const select = document.getElementById("hierarchy");
    select.value = "owner";
    select.form.requestSubmit();
  } else {
    const input = document.getElementById("filter");
    input.value = "Alternate";
    input.dispatchEvent(new Event("input", {bubbles: true}));
  }
});
</script></body>`, 1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=8000", "--dump-dom", server.URL)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("browser: %v: %s", err, output)
	}
	body := string(output)
	_, results, found := strings.Cut(body, `id="target-search-results"`)
	results, _, _ = strings.Cut(results, "</div>")
	_, nav, navFound := strings.Cut(body, `<nav class="target-tree"`)
	nav, _, _ = strings.Cut(nav, "</nav>")
	if refreshes.Load() == 0 || searches.Load() == 0 || !found || !navFound || !strings.Contains(results, `source=alternate&amp;group=targets&amp;hierarchy=owner`) ||
		!strings.Contains(nav, `value="owner" selected`) || !strings.Contains(nav, "Alternate target") ||
		strings.Contains(nav, "Primary target") {
		t.Fatalf("alternate hierarchy selection, search or refresh failed: %s", output)
	}
}
