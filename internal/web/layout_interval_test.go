package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestDefaultLayoutGraphIntervals(t *testing.T) {
	d, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	d.ConfigureLegacyGraphs(map[string]GroupPlot{
		"multitarget": {GraphName: "multitarget", LegacyIntervals: []int{1500, 3000}},
		"smokestack":  {GraphName: "smokestack", Kind: "smokestack", LegacyIntervals: []int{5000}},
	})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{{
		"host": "h", "avg": 1.0, "min": 1.0, "max": 1.0, "loss": 0.0,
	}}}); err != nil {
		t.Fatal(err)
	}
	get := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		d.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/group?source=p&group=g", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("group response: %d %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	body := get()
	if strings.Count(body, `hx-trigger="every 1500ms"`) != 1 ||
		strings.Count(body, `hx-trigger="every 5000ms"`) != 3 ||
		strings.Count(body, `hx-trigger="every 3s"`) != 1 {
		t.Fatalf("default layout intervals: %s", body)
	}
	id := regexp.MustCompile(`id="(layout-panel-0-0-[0-9a-f]+)"`).FindStringSubmatch(body)
	d.ConfigureLegacyGraphs(map[string]GroupPlot{
		"multitarget": {GraphName: "multitarget", LegacyIntervals: []int{2000}},
	})
	next := regexp.MustCompile(`id="(layout-panel-0-0-[0-9a-f]+)"`).FindStringSubmatch(get())
	if len(id) != 2 || len(next) != 2 || id[1] == next[1] {
		t.Fatalf("changed interval did not change preserved identity: %v %v", id, next)
	}
	d.ConfigureLegacyGraphs(map[string]GroupPlot{
		"multitarget": {GraphName: "multitarget", LegacyIntervals: []int{999}},
	})
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/group?source=p&group=g", nil))
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("invalid interval response: %d", response.Code)
	}
}
