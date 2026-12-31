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

func TestBrowserLivePageRefreshKeepsSelection(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test browser refresh")
	}

	d, _ := NewDashboard(5)
	d.ConfigureLayout(&Layout{IndexColumns: 1, IndexRows: 1})
	emit := func(source string, value, timestamp float64) error {
		return d.Emit(Message{Type: "fping", Source: source, TS: timestamp, Data: []map[string]any{{
			"host": source + "-host", "avg": value, "min": value, "max": value, "loss": 0.0,
		}}})
	}
	if err := emit("a", 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := emit("b", 2, 1); err != nil {
		t.Fatal(err)
	}
	handler := d.Handler()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fragments/live" && requests.Add(1) == 1 {
			if err := emit("b", 9, 2); err != nil {
				http.Error(w, "failed to emit sample", http.StatusInternalServerError)
				return
			}
		}
		if r.URL.Path != "/live" {
			handler.ServeHTTP(w, r)
			return
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, r)
		script := `<script>
document.body.addEventListener("htmx:afterSettle", function () {
  const live = document.getElementById("live");
  const nav = document.getElementById("target-navigation");
  if (live.textContent.includes("9.00 ms") && live.textContent.includes("b-host") &&
      !live.textContent.includes("a-host") && nav.querySelector('a[href="/live"][aria-current="page"]') &&
      nav !== window.initialNavigation) document.body.dataset.result = "ok";
});
window.initialNavigation = document.getElementById("target-navigation");
</script>`
		_, _ = io.WriteString(w, strings.Replace(response.Body.String(), "</body>", script+"</body>", 1))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--window-size=500,800", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=36000", "--dump-dom", server.URL+"/live?page=2")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="ok"`) {
		t.Fatalf("live refresh: %v\n%s", err, output)
	}
}

func TestBrowserLivePaginationBackForward(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test browser navigation")
	}
	d, _ := NewDashboard(5)
	d.ConfigureLayout(&Layout{IndexColumns: 1, IndexRows: 1})
	for _, source := range []string{"a", "b"} {
		if err := d.Emit(Message{Type: "fping", Source: source, TS: 1, Data: []map[string]any{{
			"host": source + "-host", "loss": 1.0,
		}}}); err != nil {
			t.Fatal(err)
		}
	}
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fixture" {
			handler.ServeHTTP(w, r)
			return
		}
		_, _ = io.WriteString(w, `<!doctype html><body><iframe id="page" src="/live"></iframe><script>
let stage = "";
document.getElementById("page").addEventListener("load", function () {
  const win = this.contentWindow, doc = this.contentDocument;
  const page = new URLSearchParams(win.location.search).get("page") || "1";
  if (stage === "" && page === "1") {
    stage = "next";
    setTimeout(() => doc.querySelector(".pagination a").click(), 50);
  } else if (stage === "next" && page === "2") {
    stage = "back";
    setTimeout(() => win.history.back(), 50);
  } else if (stage === "back" && page === "1") {
    stage = "forward";
    setTimeout(() => win.history.forward(), 50);
  } else if (stage === "forward" && page === "2" && doc.getElementById("live").textContent.includes("b-host")) {
    document.body.dataset.result = "ok";
  }
});
</script></body>`)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=8000", "--dump-dom", server.URL+"/fixture")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="ok"`) {
		t.Fatalf("live pagination back/forward: %v\n%s", err, output)
	}
}

func TestBrowserLiveWithoutJavaScript(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test browser navigation")
	}
	d, _ := NewDashboard(5)
	d.ConfigureLayout(&Layout{IndexColumns: 1, IndexRows: 1})
	for _, source := range []string{"a", "b"} {
		if err := d.Emit(Message{Type: "fping", Source: source, TS: 1, Data: []map[string]any{{"host": source + "-host", "loss": 1.0}}}); err != nil {
			t.Fatal(err)
		}
	}
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "script-src 'none'")
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--window-size=500,800", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--dump-dom", server.URL+"/live?page=2")
	output, err := cmd.CombinedOutput()
	body := string(output)
	if err != nil || !strings.Contains(body, "b-host") ||
		!strings.Contains(body, `href="/live?page=1"`) || !strings.Contains(body, `id="target-navigation" open`) {
		t.Fatalf("live view without JavaScript: %v\n%s", err, output)
	}
}
