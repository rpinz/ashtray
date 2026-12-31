package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseDashboardPingRejectsInvalidLatencyRange(t *testing.T) {
	_, _, err := parseDashboardPing(map[string]any{
		"host": "host", "avg": 4.0, "min": 1.0, "max": 3.0, "loss": 0.0,
	}, 1, 0)
	if err == nil || !strings.Contains(err.Error(), "min=1 avg=4 max=3") {
		t.Fatalf("invalid latency range diagnostic: %v", err)
	}
	_, _, err = parseDashboardPing(map[string]any{
		"host": "host", "avg": 0.10000000000000002, "min": 0.1, "max": 0.1, "loss": 0.0,
	}, 1, 0)
	if err != nil {
		t.Fatalf("floating-point equivalent latency range rejected: %v", err)
	}
}

func TestTargetMetadata(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "latency", Host: "8.8.8.8", Name: "<Google>", Color: "red", Groups: []string{"DNS & more"}}})
	if err := d.Emit(Message{Type: "fping", Source: "latency", TS: 42, Data: []map[string]any{
		{"host": "8.8.8.8", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	body := r.Body.String()
	for _, value := range []string{"&lt;Google&gt;", "8.8.8.8", "DNS &amp; more", "--target-color: red"} {
		if !strings.Contains(body, value) {
			t.Errorf("missing %q in %s", value, body)
		}
	}

}

func TestTargetColorIsSanitized(t *testing.T) {
	d, _ := NewDashboard(1)
	d.ConfigureTargets([]Target{{Source: "probe", Host: "host", Color: `red; background:url(https://evil.example)`}})
	if err := d.Emit(Message{Type: "fping", Source: "probe", TS: 1, Data: []map[string]any{{"host": "host", "loss": 1.0}}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	if strings.Contains(r.Body.String(), "evil.example") {
		t.Fatalf("unsafe color escaped into CSS: %s", r.Body.String())
	}
}
