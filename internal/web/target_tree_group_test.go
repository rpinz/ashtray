package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestGroupNavigationSharesVisibleTargetTree(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureLayout(&Layout{IndexColumns: 1, IndexRows: 1, Rows: []LayoutRow{{Columns: []LayoutColumn{{Width: 12, Kind: "smoke"}}}}})
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "h", Groups: []string{"targets"}},
		{Source: "p~edge", Host: "h", Groups: []string{"targets"}},
		{Source: "secret", Host: "private", Groups: []string{"targets"}},
	})
	d.ConfigureTargetTree([]TargetNode{
		{Label: "Network"},
		{Source: "p", Group: "targets", Label: "Public target", Depth: 1},
		{Source: "secret", Group: "targets", Label: "Private target", Depth: 1, Hidden: true},
	})
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "p~edge", LocalSource: "p", Host: "h", Sender: "Edge", History: true}})
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeHistory(map[string]bool{"p": true, "p~edge": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{}, nil
	})
	for _, row := range []struct{ source, host string }{{"p", "h"}, {"p~edge", "h"}, {"secret", "private"}} {
		if err := d.Emit(Message{Type: "fping", Source: row.source, TS: 1, Data: []map[string]any{
			{"host": row.host, "cnt": 3, "data": []float64{1, 2, 3}, "min": 1.0, "max": 3.0, "avg": 2.0, "loss": 0.0},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ source, active string }{
		{"p", `group=targets" aria-current="page">Public target`},
		{"p~edge", `group=targets" aria-current="page">Edge live`},
		{"secret", ""},
	} {
		q := url.Values{"source": {tc.source}, "group": {"targets"}}
		response := httptest.NewRecorder()
		d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/group?"+q.Encode(), nil))
		body := response.Body.String()
		_, after, found := strings.Cut(body, `<nav class="target-tree"`)
		nav, _, end := strings.Cut(after, "</nav>")
		if response.Code != http.StatusOK || !found || !end || !strings.Contains(nav, "Public target") ||
			strings.Contains(nav, "Private target") || !strings.Contains(nav, "Edge history") ||
			!strings.Contains(nav, "host=h") || !strings.Contains(body, `action="/target-search"`) {
			t.Fatalf("group %s has invalid navigation: %d %s", tc.source, response.Code, body)
		}
		if tc.active != "" && !strings.Contains(nav, tc.active) {
			t.Errorf("group %s missing current target %q: %s", tc.source, tc.active, nav)
		}
		if strings.Index(body, `<nav class="target-tree"`) > strings.Index(body, `id="group"`) {
			t.Errorf("group %s navigation is inside the refreshing region", tc.source)
		}
		fragment := httptest.NewRecorder()
		d.Handler().ServeHTTP(fragment, httptest.NewRequest(http.MethodGet, "/fragments/group?"+q.Encode(), nil))
		if fragment.Code != http.StatusOK || strings.Contains(fragment.Body.String(), `class="target-tree"`) {
			t.Fatalf("group %s fragment unexpectedly replaces navigation: %d %s", tc.source, fragment.Code, fragment.Body)
		}
	}
}
