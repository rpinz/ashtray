package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBrowserLegacyGraphFit(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test graph fitting in a browser")
	}
	d, _ := NewDashboard(2)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{
		{"host": "h", "min": 1.0, "avg": 1.0, "max": 1.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	handler := d.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fixture" {
			handler.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><div id="container" style="width:600px;height:400px"><script src="/graph?source=p.g&amp;targets=all&amp;fit=yes"></script></div>
<script>
const frame = document.querySelector("iframe"), parent = document.querySelector("#container");
frame.addEventListener("load", () => {
  const svg = frame.contentDocument.querySelector("svg");
  if (!svg) return;
  const before = [frame.clientWidth, frame.clientHeight, svg.clientHeight];
  parent.style.width = "800px"; parent.style.height = "600px";
  const after = [frame.clientWidth, frame.clientHeight, svg.clientHeight];
  document.body.dataset.sizes = before.concat(after).join(",");
  if (before[0] === 600 && before[1] === 400 && after[0] === 800 &&
      after[1] === 600 && after[2] > before[2] + 150)
    document.body.dataset.result = "ok";
});
</script>`)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=5000", "--dump-dom", server.URL+"/fixture")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="ok"`) {
		t.Fatalf("fitted graph did not resize: %v\n%s", err, output)
	}
}
