package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLegacySmokestackAdapter(t *testing.T) {
	d, _ := NewDashboard(200)
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "first", Groups: []string{"g"}},
		{Source: "p", Host: "selected", Groups: []string{"g"}},
	})
	for i, loss := range []float64{0, .2, .3, .4, .5, .9, 1} {
		row := map[string]any{"host": "selected", "loss": loss}
		if loss != 1 {
			row["min"], row["max"], row["avg"] = 1.0, 3.0, 2.0
			row["data"] = []float64{1, 1, 3}
		}
		if err := d.Emit(Message{Type: "fping", Source: "p", TS: float64(i + 1), Data: []map[string]any{row}}); err != nil {
			t.Fatal(err)
		}
	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/graph?source=p.g&type=smokestack&config=smokestack&targets=selected&id=stack", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "type=smokestack") || !strings.Contains(response.Body.String(), "targets=selected") {
		t.Fatalf("smokestack script: %d %s", response.Code, response.Body)
	}
	for _, hx := range []bool{false, true} {
		request := httptest.NewRequest(http.MethodGet, "/legacy-graph-view?source=p.g&type=smokestack&targets=selected", nil)
		if hx {
			request.Header.Set("HX-Request", "true")
		}
		response = httptest.NewRecorder()
		d.Handler().ServeHTTP(response, request)
		body := response.Body.String()
		for _, want := range []string{"legacy-smokestack-loss", "legacy-smokestack-layer", `opacity="0.6667"`, `opacity="0.3333"`, `fill="lime"`, `fill="aqua"`, `fill="blue"`, `fill="darkslateblue"`, `fill="purple"`, `fill="magenta"`} {
			if response.Code != http.StatusOK || !strings.Contains(body, want) {
				t.Fatalf("smokestack (HX=%v) missing %s: %d %s", hx, want, response.Code, body)
			}
		}
		if strings.Contains(body, `fill="red"`) || (hx && strings.Contains(body, "<!doctype")) {
			t.Fatalf("unknown latency must remain a gap: %s", body)
		}
	}
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/legacy-graph-view?source=p.g&type=smokestack&targets=missing", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "No smokestack samples") {
		t.Fatalf("unknown target: %d %s", response.Code, response.Body)
	}
}

func TestLegacySmokestackBoundsHistoryAndSelection(t *testing.T) {
	d, _ := NewDashboard(200)
	d.ConfigureTargets([]Target{
		{Source: "p", Host: "b", Groups: []string{"g"}},
		{Source: "p", Host: "a", Groups: []string{"g"}},
	})
	for i := 1; i <= 155; i++ {
		rows := make([]map[string]any, 0, 2)
		for _, host := range []string{"a", "b"} {
			rows = append(rows, map[string]any{
				"host": host, "min": float64(i), "max": float64(i), "avg": float64(i), "loss": 0.0, "data": []float64{float64(i)},
			})
		}
		if err := d.Emit(Message{Type: "fping", Source: "p", TS: float64(i), Data: rows}); err != nil {
			t.Fatal(err)
		}
	}
	histories, err := d.groupHistory("p.g")
	if err != nil {
		t.Fatal(err)
	}
	chart, err := makeLegacySmokestack(histories, nil)
	if err != nil || chart.Host != "a" || len(chart.Bars) != 150 || chart.Axes.Values[4] != "6" {
		t.Fatalf("unexpected retained graph: host=%q bars=%d axes=%v error=%v", chart.Host, len(chart.Bars), chart.Axes.Values, err)
	}
	for _, tc := range []struct {
		loss float64
		want string
	}{
		{0, "lime"}, {.2, "aqua"}, {.3, "blue"}, {.4, "darkslateblue"},
		{.5, "purple"}, {.9, "magenta"}, {1, "red"},
	} {
		t.Run(fmt.Sprint(tc.loss), func(t *testing.T) {
			if got := legacyLossColor(tc.loss); got != tc.want {
				t.Fatalf("loss %v: got %q, want %q", tc.loss, got, tc.want)
			}
		})
	}
}

func TestLegacySmokestackRejectsInvalidReplies(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{{
		"host": "h", "min": 1.0, "max": 2.0, "avg": 1.5, "loss": 0.0, "data": []float64{100},
	}}}); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/legacy-graph-view?source=p.g&type=smokestack&targets=h", nil))
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid samples accepted: %d %s", response.Code, response.Body)
	}
}
