package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGraphsrvSourceWideMessageRetention(t *testing.T) {
	d, _ := NewDashboard(2)
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "a", Groups: []string{"g"}},
		{Source: "p", Host: "b", Groups: []string{"g"}},
		{Source: "q", Host: "c", Groups: []string{"g"}},
	})
	for _, msg := range []Message{
		{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{{"host": "a", "loss": 1.0}, {"host": "b", "loss": 1.0}}},
		{Type: "fping", Source: "q", TS: 1, Data: []map[string]any{{"host": "c", "loss": 1.0}}},
		{Type: "fping", Source: "p", TS: 2, Data: []map[string]any{{"host": "a", "loss": 1.0}}},
		{Type: "fping", Source: "p", TS: 3, Data: []map[string]any{{"host": "a", "loss": 1.0}}},
	} {
		if err := d.Emit(msg); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ source, want string }{
		{"p.g", `"data":["a"]`}, {"q.g", `"data":["c"]`},
	} {
		r := httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/targets?source="+tc.source, nil))
		if !strings.Contains(r.Body.String(), tc.want) {
			t.Fatalf("%s: %s", tc.source, r.Body)
		}
	}
	if len(d.targets[targetKey{source: "p", host: "b"}]) != 1 {
		t.Fatal("RPC retention changed per-target dashboard history")
	}
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 4, Data: []map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/graph_data?source=p.g&targets=all", nil))
	if strings.Contains(r.Body.String(), `"time":2000`) || !strings.Contains(r.Body.String(), `"time":3000`) {
		t.Fatalf("empty message did not advance retention: %s", r.Body)
	}
}

func TestGraphsrvDuplicateRowsAreIndexedOnce(t *testing.T) {
	d, _ := NewDashboard(2)
	d.ConfigureTargets([]Target{{Source: "p", Host: "a", Groups: []string{"g"}}})
	for _, msg := range []Message{
		{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{{"host": "a", "loss": 1.0}}},
		{Type: "fping", Source: "p", TS: 2, Data: []map[string]any{{"host": "a", "loss": 1.0, "tag": 1}, {"host": "a", "loss": 1.0, "tag": 2}, {"host": "a", "loss": 1.0, "tag": 3}}},
	} {
		if err := d.Emit(msg); err != nil {
			t.Fatal(err)
		}

	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/graph_data?source=p.g&targets=all", nil))
	body := r.Body.String()
	if !strings.Contains(body, `"time":1000`) || !strings.Contains(body, `"time":2000`) ||
		strings.Count(body, `"time":2000`) != 1 || !strings.Contains(body, `"tag":3`) {
		t.Fatalf("duplicate input displaced history or did not use the last row: %s", body)
	}
}
