package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDashboardAuthProtectsAllRoutes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(path, []byte("operator:long:password\n"), 0600); err != nil {
		t.Fatal(err)
	}
	auth, err := LoadDashboardAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	dashboard, _ := NewDashboard(1)
	handler := auth.Protect(dashboard.Handler())
	for _, path := range []string{"/", "/fragments/targets", "/static/htmx.min.js", "/smoke-history?source=x&host=y"} {
		for _, credentials := range [][2]string{{"", ""}, {"operator", "wrong"}, {"wrong", "long:password"}} {
			request := httptest.NewRequest(http.MethodGet, path, nil)
			if credentials[0] != "" {
				request.SetBasicAuth(credentials[0], credentials[1])
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") == "" ||
				response.Header().Get("Cache-Control") != "no-store" || strings.Contains(response.Body.String(), "long:password") {
				t.Fatalf("%s: %d %#v %s", path, response.Code, response.Header(), response.Body)
			}
		}
	}
	request := httptest.NewRequest(http.MethodGet, "/fragments/targets", nil)
	request.SetBasicAuth("operator", "long:password")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Waiting for probe results") ||
		response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Vary") != "Authorization" {
		t.Fatalf("authorized request: %d %#v %s", response.Code, response.Header(), response.Body)
	}
}

func TestDashboardAuthRejectsUnsafeFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "credentials")
	for _, tc := range []struct {
		name, data string
		mode       os.FileMode
	}{
		{"empty user", ":password", 0600},
		{"empty password", "user:", 0600},
		{"multiple lines", "user:password\nother:secret\n", 0600},
		{"nul", "user:pass\x00word", 0600},
		{"control", "user:pass\tword", 0600},
		{"invalid utf8", "user:\xff", 0600},
		{"large", "user:" + strings.Repeat("x", 4096), 0600},
		{"public", "user:password", 0644},
	} {
		if err := os.WriteFile(path, []byte(tc.data), tc.mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, tc.mode); err != nil {
			t.Fatal(err)
		}
		for _, load := range []func(string) (*DashboardAuth, error){LoadDashboardAuth, LoadMetricsAuth} {
			if _, err := load(path); err == nil {
				t.Errorf("%s accepted", tc.name)
			}
		}
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, link, filepath.Join(dir, "missing")} {
		for _, load := range []func(string) (*DashboardAuth, error){LoadDashboardAuth, LoadMetricsAuth} {
			if _, err := load(path); err == nil {
				t.Errorf("unsafe path %q accepted", path)
			}
		}
	}
}
