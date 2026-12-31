package web

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFullPageTemplatesIncludeViewHead(t *testing.T) {
	names, err := fs.Glob(assets, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		content, err := assets.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(string(content)), "<!doctype html") && !strings.Contains(string(content), "{{viewHead}}") {
			t.Errorf("%s is missing view resources", name)
		}
	}
}

func TestViewAssetsAndPublicPolicy(t *testing.T) {
	status := NewPublicStatusHandler(func(context.Context) (PublicStatusPage, error) {
		return PublicStatusPage{AsOf: time.Now(), Targets: []PublicStatusTarget{{Alias: "Public", Status: "healthy"}}}, nil
	})
	for _, path := range []string{"/ui/view.js", "/ui/view.css"} {
		response := httptest.NewRecorder()
		status.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK || response.Body.Len() == 0 || response.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s: %d %v", path, response.Code, response.Header())
		}
		response = httptest.NewRecorder()
		status.ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, nil))
		if response.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST %s: %d", path, response.Code)
		}
	}
	response := httptest.NewRecorder()
	status.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/status", nil))
	if !strings.Contains(response.Header().Get("Content-Security-Policy"), ViewScriptPolicy()) ||
		!strings.Contains(response.Body.String(), `integrity="`+viewScriptHash()+`"`) ||
		strings.Contains(response.Body.String(), `href="/group`) {
		t.Fatal("public page must permit only the pinned view script and omit private navigation")
	}
}

func TestBrowserViewFallbackWithoutViewScript(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test the fallback without the view script")
	}
	dashboard, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	dash := dashboard.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ui/view.js" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path != "/" {
			dash.ServeHTTP(w, r)
			return
		}
		response := httptest.NewRecorder()
		dash.ServeHTTP(response, r)
		probe := `<script>window.addEventListener("load", function () {
  const root = document.documentElement;
  document.body.dataset.result = !root.dataset.view && !root.dataset.theme &&
    !document.querySelector(".view-switcher") && document.querySelector("#targets") &&
    getComputedStyle(document.body).backgroundColor === "rgb(0, 43, 54)" ? "ok" : "fallback";
});</script>`
		fmt.Fprint(w, strings.Replace(response.Body.String(), "</body>", probe+"</body>", 1))
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=3000", "--dump-dom", server.URL)
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="ok"`) {
		t.Fatalf("view script fallback: %v\n%s", err, output)
	}
}

func TestBrowserViewPreferenceAcrossDashboardAndPublicStatus(t *testing.T) {
	browser := os.Getenv("CHROME_BIN")
	if browser == "" {
		t.Skip("set CHROME_BIN to test view switching in a browser")
	}
	dashboard, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.ConfigureTargetTree([]TargetNode{{Source: "p", Group: "targets", Label: "Private target"}})
	status := NewPublicStatusHandler(func(context.Context) (PublicStatusPage, error) {
		return PublicStatusPage{AsOf: time.Now(), Targets: []PublicStatusTarget{{Alias: "Public service", Status: "healthy"}}}, nil
	})
	dash := dashboard.Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/test":
			fmt.Fprint(w, `<!doctype html><iframe id="page" style="width:390px;height:800px"></iframe><script>
localStorage.removeItem("ashtray-ui-view");
localStorage.removeItem("ashtray-ui-theme");
const frame = document.getElementById("page");
let step = 0, modernBackground;
frame.onload = function () {
  const doc = frame.contentDocument, root = doc.documentElement;
  const modern = doc.querySelector('[data-view-choice="modern"]');
  const legacy = doc.querySelector('[data-view-choice="legacy"]');
  const dark = doc.querySelector('[data-theme-choice="dark"]');
  const light = doc.querySelector('[data-theme-choice="light"]');
  if (!modern || !legacy || !dark || !light) { document.body.dataset.result = "missing-switch-" + step; return; }
  if (step === 0) {
    if (root.dataset.view !== "modern" || root.dataset.theme !== "dark" ||
        modern.getAttribute("aria-pressed") !== "true" || dark.getAttribute("aria-pressed") !== "true") { document.body.dataset.result = "default"; return; }
    modernBackground = frame.contentWindow.getComputedStyle(doc.body).backgroundColor;
    legacy.focus(); legacy.click();
    if (root.dataset.view !== "legacy" || root.dataset.theme !== "dark" || doc.activeElement !== legacy ||
        localStorage.getItem("ashtray-ui-view") !== "legacy" || frame.contentWindow.getComputedStyle(doc.body).backgroundColor !== modernBackground) { document.body.dataset.result = "switch"; return; }
    light.focus(); light.click();
    if (root.dataset.theme !== "light" || root.dataset.view !== "legacy" || doc.activeElement !== light ||
        light.getAttribute("aria-pressed") !== "true" || localStorage.getItem("ashtray-ui-theme") !== "light" ||
        frame.contentWindow.getComputedStyle(doc.body).backgroundColor === modernBackground) { document.body.dataset.result = "theme"; return; }
    frame.contentWindow.htmx.ajax("GET", "/fragments/navigation", {target:"#target-navigation", swap:"outerHTML"}).then(function () {
      if (root.dataset.view !== "legacy" || root.dataset.theme !== "light" || !doc.querySelector("#target-navigation")) { document.body.dataset.result = "refresh"; return; }
      step++; frame.src = "/live?hierarchy=";
    });
  } else if (step === 1) {
    if (root.dataset.view !== "legacy" || root.dataset.theme !== "light" || !doc.querySelector("#target-navigation")) { document.body.dataset.result = "navigation"; return; }
    step++; frame.src = "/status";
  } else if (step === 2) {
    if (root.dataset.view !== "legacy" || root.dataset.theme !== "light" || !doc.body.textContent.includes("Public service") || doc.body.textContent.includes("Private target")) { document.body.dataset.result = "public"; return; }
    modern.click();
    if (root.dataset.view !== "modern" || root.dataset.theme !== "light") { document.body.dataset.result = "public-switch"; return; }
    step++; frame.src = "/status";
  } else if (step === 3) {
    if (root.dataset.view !== "modern" || root.dataset.theme !== "light" || modern.getAttribute("aria-pressed") !== "true") { document.body.dataset.result = "reload"; return; }
    localStorage.setItem("ashtray-ui-view", "invalid");
    localStorage.setItem("ashtray-ui-theme", "invalid");
    step++; frame.src = "/";
  } else if (step === 4) {
    if (root.dataset.view !== "modern" || root.dataset.theme !== "dark") { document.body.dataset.result = "invalid"; return; }
    localStorage.setItem("ashtray-ui-view", "legacy");
    localStorage.removeItem("ashtray-ui-theme");
    step++; frame.src = "/";
  } else if (step === 5) {
    if (root.dataset.view !== "legacy" || root.dataset.theme !== "light" ||
        localStorage.getItem("ashtray-ui-theme") !== "light") { document.body.dataset.result = "migration"; return; }
    modern.click();
    if (root.dataset.theme !== "light") { document.body.dataset.result = "migration-switch"; return; }
    frame.contentWindow.dispatchEvent(new frame.contentWindow.StorageEvent("storage", {key:"ashtray-ui-theme", newValue:"dark"}));
    if (root.dataset.view !== "modern" || root.dataset.theme !== "dark" || dark.getAttribute("aria-pressed") !== "true") { document.body.dataset.result = "storage-theme"; return; }
    frame.contentWindow.dispatchEvent(new frame.contentWindow.StorageEvent("storage", {key:"ashtray-ui-view", newValue:"legacy"}));
    if (root.dataset.view !== "legacy" || root.dataset.theme !== "dark") { document.body.dataset.result = "storage-view"; return; }
    step++; frame.src = "/blocked-storage";
  } else {
    legacy.click(); light.click();
    document.body.dataset.result = root.dataset.view === "legacy" && root.dataset.theme === "light" ? "ok" : "blocked-storage";
  }
};
frame.src = "/";
</script>`)
		case "/status":
			recorder := httptest.NewRecorder()
			status.ServeHTTP(recorder, r)
			for key, values := range recorder.Header() {
				for _, value := range values {
					if key == "Content-Security-Policy" {
						value = strings.Replace(value, "frame-ancestors 'none'", "frame-ancestors 'self'", 1)
					}
					w.Header().Add(key, value)
				}
			}
			w.WriteHeader(recorder.Code)
			_, _ = w.Write(recorder.Body.Bytes())
		case "/blocked-storage":
			request := r.Clone(r.Context())
			request.URL.Path = "/"
			recorder := httptest.NewRecorder()
			dash.ServeHTTP(recorder, request)
			body := strings.Replace(recorder.Body.String(), `<link rel="stylesheet" href="/ui/view.css">`,
				`<script>Object.defineProperty(window,"localStorage",{get(){throw Error("blocked")}})</script><link rel="stylesheet" href="/ui/view.css">`, 1)
			fmt.Fprint(w, body)
		default:
			dash.ServeHTTP(w, r)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, browser, "--headless", "--disable-gpu", "--disable-background-networking",
		"--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "chrome"),
		"--virtual-time-budget=5000", "--dump-dom", server.URL+"/test")
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `data-result="ok"`) {
		t.Fatalf("view switching: %v\n%s", err, output)
	}
}
