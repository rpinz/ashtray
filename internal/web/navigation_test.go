package web

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDashboardNavigationAndHistoryContext(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargetTree([]TargetNode{
		{Label: "Target", Source: "p", Group: "targets"},
		{Label: "Hidden", Source: "private", Group: "targets", Hidden: true},
		{Label: "Owners", Hierarchy: "owner", HierarchyHeader: true, Alternate: true},
		{Label: "Target by owner", Source: "p", Group: "targets", Hierarchy: "owner", Alternate: true},
	})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "host"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 90, Until: 110, Step: 10, Points: []SmokeHistoryPoint{{Loss: 0, Median: 1, Pings: []float64{1}}}}, nil
	})
	handler := d.Handler()
	request := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w
	}
	page := request("/?hierarchy=owner").Body.String()
	if strings.Contains(page, `href="/status"`) || strings.Contains(page, `href="/incident-traces"`) ||
		strings.Contains(page, `href="/maintenance"`) || strings.Contains(page, "Hidden") ||
		!strings.Contains(page, `source=p&amp;host=host&amp;hierarchy=owner`) {
		t.Fatalf("unexpected initial navigation: %s", page)
	}
	if strings.Index(page, `id="target-navigation"`) > strings.Index(page, `id="targets"`) {
		t.Fatal("navigation is inside the refreshing target region")
	}
	if strings.Contains(request("/fragments/targets?hierarchy=owner").Body.String(), `id="target-navigation"`) {
		t.Fatal("target refresh replaces the navigation")
	}
	d.ConfigurePublicStatus(true)
	d.ConfigureOperationalPages(true, true)
	page = request("/?hierarchy=owner").Body.String()
	for _, path := range []string{"/status", "/incident-traces", "/maintenance"} {
		if !strings.Contains(page, `href="`+path+`"`) {
			t.Errorf("enabled page %s is not reachable", path)
		}
	}
	group := request("/group?source=p&group=targets&hierarchy=owner").Body.String()
	if !strings.Contains(group, `hx-get="/fragments/group?source=p&amp;group=targets&amp;hierarchy=owner"`) {
		t.Fatal("group refresh loses its selected hierarchy")
	}
	history := request("/smoke-history?source=p&host=host&hierarchy=owner").Body.String()
	for _, want := range []string{
		`<!doctype html>`, `id="target-navigation"`,
		`group=targets&amp;hierarchy=owner`, `hierarchy=owner&amp;range=`,
	} {
		if !strings.Contains(history, want) {
			t.Errorf("history missing %q", want)
		}

	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=host&hierarchy=owner", nil)
	r.Header.Set("HX-Request", "true")
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "<!doctype html>") ||
		!strings.Contains(w.Body.String(), `aria-label="History location"`) {
		t.Fatalf("invalid history fragment: %d %s", w.Code, w.Body)
	}
}

func TestNavigationFragmentUsesDashboardAuthentication(t *testing.T) {
	d, _ := NewDashboard(5)
	auth := &DashboardAuth{user: sha256.Sum256([]byte("viewer")), password: sha256.Sum256([]byte("password"))}
	handler := auth.Protect(d.Handler())
	r := httptest.NewRequest(http.MethodGet, "/fragments/navigation", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated navigation: %d", w.Code)
	}
	r = httptest.NewRequest(http.MethodPost, "/fragments/navigation", nil)
	r.SetBasicAuth("viewer", "password")
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("navigation POST: %d", w.Code)
	}
}
