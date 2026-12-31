package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTargetSearch(t *testing.T) {
	d, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}

	d.ConfigureTargetTree([]TargetNode{
		{Label: "Router", Title: "North <gateway>", Source: "site/router", Group: "targets"},
		{Label: "Hidden router", Title: "North secret", Source: "site/hidden", Group: "targets", Hidden: true},
		{Label: "Site", Title: "Northern group"},
	})
	handler := d.Handler()
	request := httptest.NewRequest(http.MethodGet, "/target-search?filter="+url.QueryEscape("^north"), nil)
	request.Header.Set("HX-Request", "true")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.Contains(body, "Router") ||
		!strings.Contains(body, "Site") || !strings.Contains(body, "&lt;gateway&gt;") ||
		!strings.Contains(body, "source=site%2Frouter") || strings.Contains(body, "Hidden router") ||
		strings.Contains(body, "<!doctype") {
		t.Fatalf("unexpected search response %d: %s", response.Code, body)
	}
	for _, query := range []string{"[", strings.Repeat("a", 257)} {
		response = httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/target-search?filter="+url.QueryEscape(query), nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `role="alert"`) ||
			!strings.Contains(response.Body.String(), "<!doctype html>") {
			t.Fatalf("invalid search did not display an error: %d %s", response.Code, response.Body.String())
		}
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/target-search", nil))
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST search returned %d", response.Code)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if !strings.Contains(response.Body.String(), `hx-get="/target-search"`) {
		t.Fatal("dashboard omitted target search")
	}
	d.ConfigureTargetSearch(true)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/target-search?filter=North%20%3Cgateway%3E", nil))
	if !strings.Contains(response.Body.String(), "Router") {
		t.Fatalf("literal title search failed: %s", response.Body)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/target-search?filter=%5B", nil))
	if strings.Contains(response.Body.String(), `role="alert"`) || !strings.Contains(response.Body.String(), "No matching targets") {
		t.Fatalf("literal metacharacter was not accepted: %s", response.Body)
	}
}

func TestBrowserTargetSearch(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test HTMX with a browser")
	}

	d, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	d.ConfigureTargetTree([]TargetNode{{Label: "Router", Source: "router", Group: "targets"}})
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			handler.ServeHTTP(w, r)
			return
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, r)
		body := strings.Replace(response.Body.String(), "</body>", `<script>
window.addEventListener("load", function () {
  const input = document.getElementById("filter");
  input.value = "router";
  input.dispatchEvent(new Event("input", {bubbles: true}));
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
	_, results, found := strings.Cut(string(output), `id="target-search-results"`)
	results, _, _ = strings.Cut(results, "</div>")
	if !found || !strings.Contains(results, `<a href="/group?source=router&amp;group=targets">Router</a>`) {
		t.Fatalf("HTMX search did not display results: %s", output)
	}
}
