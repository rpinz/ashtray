package web

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLiveViewSeparatesAndPaginatesMeasurements(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureLayout(&Layout{IndexColumns: 2, IndexRows: 1})
	d.ConfigureTargetTree([]TargetNode{
		{HierarchyHeader: true, Hierarchy: "owner", Label: "Owner"},
		{Source: "a", Group: "targets", Label: "A"},
		{Source: "b", Group: "targets", Label: "B"},
		{Source: "c", Group: "targets", Label: "C"},
		{Source: "secret", Group: "targets", Hidden: true},
		{Source: "a", Group: "targets", Hierarchy: "owner", Alternate: true, Label: "A"},
		{Source: "c", Group: "targets", Hierarchy: "owner", Alternate: true, Label: "C"},
	})
	sources := []string{"a", "b", "c", "secret"}
	targets := make([]Target, 0, len(sources))
	for _, source := range sources {
		targets = append(targets, Target{Source: source, Host: source + "-host", Groups: []string{"targets"}})
	}
	d.ConfigureTargets(targets)
	for _, source := range sources {
		if err := d.Emit(Message{Type: "fping", Source: source, TS: 42, Data: []map[string]any{{
			"host": source + "-host", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0,
		}}}); err != nil {
			t.Fatal(err)
		}
	}
	request := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		d.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}
	for _, path := range []string{"/", "/fragments/targets?page=2"} {
		w := request(path)
		if w.Code != http.StatusOK || strings.Contains(w.Body.String(), `class="updated"`) {
			t.Fatalf("%s still contains live cards: %d %s", path, w.Code, w.Body)
		}
	}
	for _, tc := range []struct {
		path, present, absent string
	}{
		{"/live", "a-host", "c-host"},
		{"/fragments/live?page=2", "c-host", "a-host"},
		{"/fragments/live?page=999", "c-host", "a-host"},
		{"/fragments/live?hierarchy=owner", "c-host", "b-host"},
	} {
		w := request(tc.path)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tc.present) ||
			strings.Contains(w.Body.String(), tc.absent) || strings.Contains(w.Body.String(), "secret-host") {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body)
		}
	}
	page := request("/live?page=2").Body.String()
	for _, want := range []string{
		`hx-get="/fragments/live?page=2"`, `href="/live?page=1"`, `aria-current="page">Live</a>`,
		`hx-get="/fragments/navigation?page=live"`, "In-memory data resets",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("live page missing %q", want)
		}
	}
	nav := request("/fragments/navigation?page=live&hierarchy=owner").Body.String()
	if !strings.Contains(nav, `href="/live?hierarchy=owner" aria-current="page"`) ||
		!strings.Contains(nav, `action="/live"`) {
		t.Fatal("live navigation lost its active page or hierarchy")
	}
	for _, path := range []string{"/live?page=0", "/live?page=bad", "/live?hierarchy=unknown"} {
		if got := request(path).Code; got != http.StatusBadRequest {
			t.Errorf("%s returned %d", path, got)
		}
	}
}

func TestLiveViewEmptyFallbackAndAuthentication(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureLayout(&Layout{})
	auth := &DashboardAuth{user: sha256.Sum256([]byte("viewer")), password: sha256.Sum256([]byte("password"))}
	handler := auth.Protect(d.Handler())
	for _, path := range []string{"/live", "/fragments/live"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s: %d", path, w.Code)
		}

		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.SetBasicAuth("viewer", "password")
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "No live samples available") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		r = httptest.NewRequest(http.MethodPost, path, nil)
		r.SetBasicAuth("viewer", "password")
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s POST: %d", path, w.Code)
		}
	}
	for i := 0; i < 10; i++ {
		if err := d.Emit(Message{Type: "fping", Source: fmt.Sprintf("p%02d", i), TS: 1, Data: []map[string]any{{"host": "host", "loss": 1.0}}}); err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	d.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	if strings.Count(w.Body.String(), `class="updated"`) != 9 || !strings.Contains(w.Body.String(), "Next measurements") {
		t.Fatal("default live page size is not nine")
	}
}

func TestLiveViewKeepsTextLogsOnOverview(t *testing.T) {
	d, _ := NewDashboard(5)
	if err := d.Emit(Message{Type: "logparse", Source: "logs", TS: 42, Data: []map[string]any{{
		"path": "/log", "state": "ready", "count": 17,
	}}}); err != nil {
		t.Fatal(err)
	}
	overview := httptest.NewRecorder()
	d.Handler().ServeHTTP(overview, httptest.NewRequest(http.MethodGet, "/fragments/targets", nil))
	if !strings.Contains(overview.Body.String(), "ready") || strings.Contains(overview.Body.String(), ">17</strong> count") {
		t.Fatalf("overview misplaced log fields: %s", overview.Body)
	}
	live := httptest.NewRecorder()
	d.Handler().ServeHTTP(live, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	if !strings.Contains(live.Body.String(), ">17</strong> count") || strings.Contains(live.Body.String(), "ready") {
		t.Fatalf("live view misplaced log fields: %s", live.Body)
	}
}

func TestLiveViewPreservesSenderVisibility(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargetTree([]TargetNode{
		{HierarchyHeader: true, Hierarchy: "owner", Label: "Owner"},
		{Source: "a", Group: "targets", Label: "A"},
		{Source: "b", Group: "targets", Label: "B", Hidden: true},
		{Source: "a", Group: "targets", Hierarchy: "owner", Alternate: true, Label: "A"},
	})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{
		{Source: "a~edge", LocalSource: "a", Host: "visible", Sender: "edge"},
		{Source: "b~edge", LocalSource: "b", Host: "hidden", Sender: "edge"},
	})
	for _, sample := range []struct{ source, host string }{{"a~edge", "visible"}, {"b~edge", "hidden"}} {
		if err := d.Emit(Message{Type: "fping", Source: sample.source, TS: 42, Data: []map[string]any{{"host": sample.host, "loss": 1.0}}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/fragments/live", "/fragments/live?hierarchy=owner"} {
		w := httptest.NewRecorder()
		d.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "a~edge") ||
			strings.Contains(w.Body.String(), "b~edge") || strings.Contains(w.Body.String(), ">hidden<") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}
