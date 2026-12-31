package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMTRRouteGraph(t *testing.T) {
	d, _ := NewDashboard(2)
	d.ConfigureTargets([]Target{{Source: "mtr", Host: "target", Groups: []string{"route"},
		GroupDetails: map[string]TargetDisplay{"route": {Name: "Destination <safe>"}}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "mtr", Name: "route", Kind: "mtr"}})
	records := []map[string]any{
		{"host": "target", "hops": []string{"a"}, "data": map[string]any{
			"a": map[string]any{"host": "a", "avg": 50.0, "min": 40.0, "max": 60.0, "loss": 0.0},
		}},
		{"host": "target", "hops": []string{"a", "b"}, "data": map[string]any{
			"a": map[string]any{"host": "a", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0},
			"b": map[string]any{"host": "b", "loss": 1.0},
		}},
		{"host": "target", "hops": []string{"b", "missing", "a"}, "data": map[string]any{
			"a": map[string]any{"host": "a", "loss": 1.0},
			"b": map[string]any{"host": "b", "avg": 6.0, "min": 4.0, "max": 8.0, "loss": 0.25},
		}},
	}
	for i, row := range records {
		if err := d.Emit(Message{Type: "fping_mtr", Source: "mtr", TS: float64(i + 1), Data: []map[string]any{row}}); err != nil {
			t.Fatal(err)
		}
	}
	groups := d.groupCharts()
	if len(groups) != 1 || groups[0].Kind != "mtr" || len(groups[0].MTR) != 1 || len(groups[0].MTR[0].Hops) != 3 {
		t.Fatalf("unexpected MTR route: %#v", groups)
	}
	hops := groups[0].MTR[0].Hops
	if hops[0].Host != "b" || hops[0].Average != "6.00 ms" || hops[0].Loss != "25.0%" ||
		hops[1].Host != "missing" || hops[1].HasLoss || hops[2].Host != "a" ||
		hops[2].Loss != "100.0%" || len(hops[2].Whiskers) != 1 || hops[2].Whiskers[0].MaxY != "61.25" {
		t.Fatalf("unexpected MTR hops: %#v", hops)
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/", nil))
	body := r.Body.String()
	assertGraphGrids(t, body)
	for _, want := range []string{"MTR Destination &lt;safe&gt;", "MTR latency and loss for target", "mtr-loss", "--mtr-color: #2aa198", "25.0%", ">missing</td>",
		"Latency (ms)", "Loss (%)", "Hop number", `title="8"`, `style="left: 50.00%">2`, `x1="150.00" x2="150.00"`} {
		if r.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("missing %q: %d %s", want, r.Code, body)
		}
	}
	d.ConfigureLayout(&Layout{IndexColumns: 3, IndexRows: 3, Rows: []LayoutRow{
		{Height: 50, Columns: []LayoutColumn{{Width: 12, Kind: "mtr", Field: "avg"}}},
	}})
	r = httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?source=mtr&group=route", nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "MTR Destination &lt;safe&gt;") {
		t.Fatalf("missing MTR custom layout: %d %s", r.Code, r.Body)
	}
	assertGraphGrids(t, r.Body.String())
}

func TestMTRRouteWithoutHopMeasurements(t *testing.T) {
	d, _ := NewDashboard(1)
	d.ConfigureTargets([]Target{{Source: "mtr", Host: "target", Groups: []string{"route"}}})
	d.ConfigureGroupPlots([]GroupPlot{{Source: "mtr", Name: "route", Kind: "mtr"}})
	if err := d.Emit(Message{Type: "fping_mtr", Source: "mtr", TS: 1, Data: []map[string]any{{
		"host": "target", "hops": []string{"unknown"}, "data": map[string]any{},
	}}}); err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/", nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "MTR target") ||
		!strings.Contains(r.Body.String(), ">unknown</td>") || strings.Contains(r.Body.String(), `class="mtr-loss"`) {
		t.Fatalf("missing unmeasured MTR route: %d %s", r.Code, r.Body)
	}
}

func TestMTRHopRetentionFollowsRouteRecords(t *testing.T) {
	d, _ := NewDashboard(2)
	d.ConfigureTargets([]Target{
		{Source: "mtr", Host: "first", Groups: []string{"route"}},
		{Source: "mtr", Host: "second", Groups: []string{"route"}},
	})
	row := func(target, hop string) map[string]any {
		return map[string]any{"host": target, "hops": []string{hop}, "data": map[string]any{
			hop: map[string]any{"host": hop, "loss": 1.0},
		}}
	}
	for i, rows := range [][]map[string]any{
		{row("first", "old"), row("second", "keep")},
		{row("first", "new")},
		{row("first", "new")},
	} {
		if err := d.Emit(Message{Type: "fping_mtr", Source: "mtr", TS: float64(i + 1), Data: rows}); err != nil {
			t.Fatal(err)
		}
	}
	charts := d.groupCharts()
	if len(charts) != 1 || len(charts[0].Series) != 2 ||
		charts[0].Series[0].Host != "first / hop 1: new" || charts[0].Series[1].Host != "second / hop 1: keep" {
		t.Fatalf("unexpected retained hops: %#v", charts)
	}
	if _, exists := d.firstSeen[targetKey{source: "mtr", host: "old", route: "first"}]; exists {
		t.Fatal("expired hop still has a first-seen entry")
	}
	if _, exists := d.targets[targetKey{source: "mtr", host: "old", route: "first"}]; exists {
		t.Fatal("expired hop still has a target history")
	}
	cards := d.cards()
	if len(cards) != 2 || cards[0].Host != "first / hop 1: new" || cards[1].Host != "second / hop 1: keep" {
		t.Fatalf("unexpected retained hop cards: %#v", cards)
	}
	second := targetKey{source: "mtr", host: "keep", route: "second"}
	if got, want := d.targets[second][0].sequence, d.routes[targetKey{source: "mtr", host: "second"}][0].sequence; got != want {
		t.Fatalf("second row hop sequence = %d, want route sequence %d", got, want)
	}
}
