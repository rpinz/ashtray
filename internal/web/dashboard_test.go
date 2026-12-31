package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestDashboardRendersProbeHistory(t *testing.T) {
	d, err := NewDashboard(2)
	if err != nil {
		t.Fatal(err)
	}
	host := `<host & "name">`
	for i := 1; i <= 3; i++ {
		if err := d.Emit(Message{
			Type: "fping", Source: "probe", TS: float64(i),
			Data: []map[string]any{{"host": host, "avg": float64(i), "min": float64(i), "max": float64(i), "loss": 0.0}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/live", nil))
	body := r.Body.String()
	for _, expected := range []string{"htmx.min.js", `hx-get="/fragments/live?page=1"`, "&lt;host", "3.00 ms", "0.0%"} {
		if !strings.Contains(body, expected) {
			t.Errorf("missing %q in %s", expected, body)
		}
	}
	if strings.Contains(body, host) {
		t.Fatal("host was not HTML-escaped")
	}
	if strings.Contains(body, "ZgotmplZ") || !strings.Contains(body, "<polyline points=") {
		t.Fatal("graph coordinates were not rendered")
	}
	assertGraphGrids(t, body)
	if got := len(d.targets[targetKey{source: "probe", host: host}]); got != 2 {
		t.Fatalf("history length = %d, want 2", got)
	}
}

func TestLiveFriendlyNamesKeepDistinctIdentities(t *testing.T) {
	d, _ := NewDashboard(2)
	d.ConfigureTargets([]Target{
		{Source: "a", Host: "first", Name: "path/a / Name", FriendlyName: "<Name>"},
		{Source: "b", Host: "second", Name: "path/b / Name", FriendlyName: "<Name>"},
	})
	for _, row := range []struct{ source, host string }{{"a", "first"}, {"b", "second"}} {
		if err := d.Emit(Message{Type: "fping", Source: row.source, TS: 1, Data: []map[string]any{{
			"host": row.host, "avg": 1.0, "min": 1.0, "max": 1.0, "loss": 0.0,
		}}}); err != nil {
			t.Fatal(err)
		}
	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	body := response.Body.String()
	for _, want := range []string{"<h2>&lt;Name&gt;</h2>", "Host: first", "Host: second", "Source: a", "Source: b", "path/a / Name", "path/b / Name"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	if strings.Count(body, "<h2>&lt;Name&gt;</h2>") != 2 {
		t.Fatal("duplicate friendly names did not retain both targets")
	}
}

func TestDashboardRejectsInvalidMessagesAtomically(t *testing.T) {
	d, _ := NewDashboard(2)
	err := d.Emit(Message{Type: "fping", Source: "probe", TS: 1, Data: []map[string]any{
		{"host": "good", "avg": 1.0, "min": 1.0, "max": 1.0, "loss": 0.0},
		{"host": "bad", "loss": 0.0},
	}})
	if err == nil || len(d.cards()) != 0 {
		t.Fatalf("invalid message must not be stored: %v", err)
	}
	if err := d.Emit(Message{Type: "other", Source: "probe"}); err == nil {
		t.Fatal("expected unsupported message error")
	}
}

func TestDashboardLossBreaksGraphLine(t *testing.T) {
	d, _ := NewDashboard(4)
	for _, row := range []map[string]any{
		{"host": "host", "avg": 1.0, "min": 1.0, "max": 1.0, "loss": 0.0},
		{"host": "host", "loss": 1.0},
		{"host": "host", "avg": 2.0, "min": 2.0, "max": 2.0, "loss": 0.0},
	} {
		if err := d.Emit(Message{Type: "fping", Source: "probe", TS: 1, Data: []map[string]any{row}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(d.cards()[0].Lines); got != 2 {
		t.Fatalf("got %d graph lines, want 2", got)
	}
}

func TestDashboardHTTP(t *testing.T) {
	d, _ := NewDashboard(2)
	for _, tc := range []struct {
		method, path, contains string
		status                 int
	}{
		{"GET", "/fragments/targets", "Waiting for probe results", http.StatusOK},
		{"GET", "/static/htmx.min.js", "htmx", http.StatusOK},
		{"GET", "/favicon.ico", "<svg", http.StatusOK},
		{"POST", "/favicon.ico", "method not allowed", http.StatusMethodNotAllowed},
		{"GET", "/missing", "404", http.StatusNotFound},
		{"POST", "/", "method not allowed", http.StatusMethodNotAllowed},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			r := httptest.NewRecorder()
			d.Handler().ServeHTTP(r, httptest.NewRequest(tc.method, tc.path, nil))
			if r.Code != tc.status || !strings.Contains(r.Body.String(), tc.contains) {
				t.Fatalf("status %d, body %q", r.Code, r.Body.String())
			}
			if got := r.Header().Values("Referrer-Policy"); len(got) != 1 || got[0] != ReferrerPolicy {
				t.Fatalf("referrer policy %q", got)
			}
		})
	}
}

func TestDashboardLogMetrics(t *testing.T) {
	d, _ := NewDashboard(2)
	if err := d.Emit(Message{Type: "logparse", Source: "geth", TS: 42, Data: []map[string]any{
		{"path": "/tmp/geth.log", "bps": 2.5, "blocks": int64(5), "ts": 42.0},
	}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	body := r.Body.String()
	for _, expected := range []string{"/tmp/geth.log", ">2.5</strong> bps", ">5</strong> blocks"} {
		if !strings.Contains(body, expected) {
			t.Errorf("missing %q in %s", expected, body)
		}
	}
	if strings.Contains(body, "loss") || strings.Contains(body, " ms") {
		t.Fatal("log metrics must not be labelled as ping latency")
	}
}

func TestDashboardMTR(t *testing.T) {
	d, _ := NewDashboard(5)
	msg := Message{Type: "fping_mtr", Source: "route", TS: 42, Data: []map[string]any{{
		"host": "target",
		"hops": []any{"10.0.0.2", "10.0.0.1"},
		"data": map[string]any{
			"10.0.0.2": map[string]any{"host": "10.0.0.2", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0},
			"10.0.0.1": map[string]any{"host": "10.0.0.1", "loss": 1.0},
		},
	}}}
	if err := d.Emit(msg); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	body := r.Body.String()
	first, second := strings.Index(body, "target / hop 1: 10.0.0.2"), strings.Index(body, "target / hop 2: 10.0.0.1")
	if first < 0 || second < first || !strings.Contains(body, "2.00 ms") || !strings.Contains(body, "100.0%") {
		t.Fatalf("unexpected MTR dashboard: %s", body)
	}
	msg.Data[0]["data"].(map[string]any)["10.0.0.1"] = map[string]any{"host": []string{"bad"}}
	if err := d.Emit(msg); err == nil || len(d.targets[targetKey{source: "route", host: "10.0.0.2", route: "target"}]) != 1 {
		t.Fatalf("invalid MTR message was not rejected atomically: %v", err)
	}
}

func TestDashboardConcurrentUpdatesAndRequests(t *testing.T) {
	d, _ := NewDashboard(10)
	handler := d.Handler()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := d.Emit(Message{Type: "fping", Source: "probe", TS: 1, Data: []map[string]any{
				{"host": "host", "avg": 1.0, "min": 1.0, "max": 1.0, "loss": 0.0},
			}}); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			r := httptest.NewRecorder()
			handler.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/targets", nil))
			if r.Code != http.StatusOK {
				t.Errorf("status = %d", r.Code)
			}
		}()
	}
	wg.Wait()
}
