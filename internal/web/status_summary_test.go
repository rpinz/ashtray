package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStatusSummaryScopeAndRefresh(t *testing.T) {
	d, _ := NewDashboard(5)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	status := "critical"
	d.ConfigureStatusSummary(func() PublicStatusPage {
		return PublicStatusPage{AsOf: now, Targets: []PublicStatusTarget{
			{Alias: "private-name", Status: status},
			{Status: "warning"}, {Status: "unknown"}, {Status: "healthy"},
			{Status: "maintenance"}, {Status: "unexpected"},
		}}
	})
	for _, path := range []string{"/", "/fragments/status-summary"} {
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		body := response.Body.String()
		for _, want := range []string{"Only targets selected for the public status page", "Critical: 1", "Warning: 1", "Unknown: 2", "Healthy: 1", "Maintenance: 1", "2026-01-02T03:04:05Z"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q: %s", path, want, body)
			}
		}
		if response.Code != http.StatusOK || strings.Contains(body, "private-name") {
			t.Fatalf("%s: %d %s", path, response.Code, body)
		}
	}
	status = "healthy"
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/status-summary", nil))
	if !strings.Contains(response.Body.String(), "Healthy: 2") || !strings.Contains(response.Body.String(), "Critical: 0") {
		t.Fatalf("status did not refresh: %s", response.Body)
	}
	d.ConfigureStatusSummary(nil)
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/status-summary", nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("unconfigured status returned %d", response.Code)
	}
}
