package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/web"
)

func TestMaintenanceStatusOnlySelectedLocalTargetsAtBoundaries(t *testing.T) {
	cfg := maintenancePauseFixture()
	document := maintenancePauseDocument("pause-measurements", `["site/a"]`, `[]`)
	pause, err := DecodeLocalMaintenancePause(strings.NewReader(document), cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	for _, test := range []struct {
		at   time.Time
		want bool
	}{
		{start.Add(-time.Nanosecond), false},
		{start, true},
		{end.Add(-time.Nanosecond), true},
		{end, false},
	} {
		status := pause.StatusAt(test.at)
		if !status.Enabled || len(status.Targets) != 1 || status.Targets[0].Path != "site/a" || status.Targets[0].Active != test.want {
			t.Errorf("at %s: %#v", test.at, status)
		}
	}
}

func TestMaintenanceStatusRequiresDashboardAuthAndEscapesTarget(t *testing.T) {
	dir := t.TempDir()
	authPath := filepath.Join(dir, "auth")
	if err := os.WriteFile(authPath, []byte("operator:password\n"), 0600); err != nil {
		t.Fatal(err)
	}
	auth, err := web.LoadDashboardAuth(authPath)
	if err != nil {
		t.Fatal(err)
	}
	path := `site/<script>alert(1)</script>`
	source := smokeSourceID(path)
	cfg := Config{
		SmokeTargets: map[string]smokeping.SlaveTarget{source: {Path: path, Host: "localhost"}},
		Probes:       []fping.Probe{{Name: source}},
		ProbeOutputs: map[string][]string{source: {"vodka"}},
	}
	document := maintenancePauseDocument("pause-measurements", fmt.Sprintf(`[%q]`, path), `[]`)
	pause, err := DecodeLocalMaintenancePause(strings.NewReader(document), cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	next := auth.Protect(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("dashboard"))
	}))
	handler := WithMaintenanceStatus(next, auth, pause)
	for _, tc := range []struct {
		name       string
		target     string
		auth       bool
		wantStatus int
	}{
		{"page unauthorized", "/maintenance", false, http.StatusUnauthorized},
		{"page authorized", "/maintenance", true, http.StatusOK},
		{"fallback unauthorized", "/", false, http.StatusUnauthorized},
		{"fallback authorized", "/", true, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			if tc.auth {
				req.SetBasicAuth("operator", "password")
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			if recorder.Code != tc.wantStatus {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
			if tc.name == "page authorized" {
				body := recorder.Body.String()
				if strings.Contains(body, "<script>") || !strings.Contains(body, "&lt;script&gt;") {
					t.Fatalf("target path not escaped: %s", body)
				}
				if !strings.Contains(body, "not a health or recovery assessment") ||
					!strings.Contains(body, `src="/ui/view.js"`) ||
					recorder.Header().Get("Cache-Control") != "no-store" ||
					!strings.Contains(recorder.Header().Get("Content-Security-Policy"), web.ViewScriptPolicy()) {
					t.Fatalf("missing safety text or headers: %s", body)
				}
			}
		})
	}
}

func TestMaintenanceStatusDisabledAndRequestValidation(t *testing.T) {
	var pause *MaintenancePause
	handler := WithMaintenanceStatus(http.NotFoundHandler(), nil, pause)
	for _, tc := range []struct {
		method, path string
		status       int
		wantBody     string
	}{
		{http.MethodGet, "/maintenance", http.StatusOK, "Maintenance scheduling is disabled."},
		{http.MethodHead, "/maintenance", http.StatusOK, ""},
		{http.MethodPost, "/maintenance", http.StatusMethodNotAllowed, "method not allowed"},
		{http.MethodGet, "/maintenance?target=site/a", http.StatusBadRequest, "query parameters"},
		{http.MethodGet, "/maintenance/", http.StatusNotFound, "404"},
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(tc.method, tc.path, nil))
		if recorder.Code != tc.status || !strings.Contains(recorder.Body.String(), tc.wantBody) {
			t.Errorf("%s %s: status=%d body=%q", tc.method, tc.path, recorder.Code, recorder.Body.String())
		}
		if tc.method == http.MethodHead && recorder.Body.Len() != 0 {
			t.Error("HEAD wrote a body")
		}
	}
	cfg := maintenancePauseFixture()
	document := strings.Replace(maintenancePauseDocument("pause-measurements", `["site/a"]`, `[]`), `"enabled":true`, `"enabled":false`, 1)
	disabled, err := DecodeLocalMaintenancePause(strings.NewReader(document), cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	status := disabled.StatusAt(time.Now())
	if status.Enabled || len(status.Targets) != 0 {
		t.Fatalf("disabled schedule disclosed targets: %#v", status)
	}
}
