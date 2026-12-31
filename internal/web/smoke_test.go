package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSmokeChartRankedRepliesAndLoss(t *testing.T) {
	history := []sample{
		{max: 9, loss: 0, raw: []byte(`{"cnt":5,"data":[9,1,5,2,4]}`)},
		{max: 9, loss: .2, raw: []byte(`{"cnt":5,"data":[9,4,1,2]}`)},
		{loss: 1, raw: []byte(`{"cnt":5,"data":[]}`)},
		{max: 9, raw: []byte(`{"cnt":2,"data":[2,9]}`)},
	}
	got := smokeChart(history)
	if len(got) != 4 {
		t.Fatalf("unexpected columns: %#v", got)
	}
	if got[0].Median != "52.22" || len(got[0].Layers) != 2 ||
		got[0].Layers[0] != (smokeLayer{Low: "80.56", High: "5.00"}) ||
		got[0].Layers[1] != (smokeLayer{Low: "71.11", High: "42.78"}) {
		t.Errorf("unexpected complete distribution: %#v", got[0])
	}
	if got[1].Median != "52.22" || len(got[1].Layers) != 1 ||
		got[1].Layers[0] != (smokeLayer{Low: "71.11", High: "5.00"}) || got[1].LossHeight != "1.60" {
		t.Errorf("missing reply should pad outer ranks: %#v", got[1])
	}
	if got[2].HasMedian || len(got[2].Layers) != 0 || got[2].LossHeight != "8.00" {
		t.Errorf("all-loss sample: %#v", got[2])
	}
	if !got[3].HasMedian || got[3].Median != "5.00" || len(got[3].Layers) != 0 || got[3].LossX != "298.00" {
		t.Errorf("two-ping sample should not have smoke layers: %#v", got[3])
	}
}

func TestSmokeChartRemoteMedian(t *testing.T) {
	history := []sample{
		{max: 9, raw: []byte(`{"cnt":3,"data":[1,2,9],"median":2,"smoke_remote":true}`)},
		{max: 9, raw: []byte(`{"cnt":3,"data":[1,2,9],"smoke_remote":true}`)},
	}
	columns := smokeChart(history)
	if len(columns) != 2 || !columns[0].HasMedian || columns[0].Median != "71.11" || columns[1].HasMedian || len(columns[1].Layers) != 1 {
		t.Fatalf("remote median should remain unknown when omitted: %#v", columns)
	}
}

func TestSmokePanel(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureLayout(&Layout{IndexColumns: 1, IndexRows: 1, Rows: []LayoutRow{
		{Height: 50, Columns: []LayoutColumn{{Width: 12, Kind: "smoke", Name: "distribution"}}},
	}})
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	if err := d.Emit(Message{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{
		{"host": "h", "cnt": 5, "data": []float64{1, 2, 4, 5, 9}, "min": 1.0, "max": 9.0, "avg": 4.2, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}

	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?source=p&group=g", nil))
	body := r.Body.String()
	if r.Code != http.StatusOK || !strings.Contains(body, "Smoke latency distribution for h") ||
		strings.Count(body, `class="smoke-layer"`) != 2 || !strings.Contains(body, `class="smoke-median"`) {
		t.Fatalf("unexpected smoke panel: %d %s", r.Code, body)
	}
	assertGraphGrids(t, body)
}

func TestCommandDashboardRejectsNonLatencyData(t *testing.T) {
	d, _ := NewDashboard(5)
	for _, row := range []map[string]any{
		nil,
		{"host": "h", "value": 42},
		{"host": "h", "loss": 0.0},
		{"loss": 1.0},
	} {
		err := d.Emit(Message{Type: "command", Source: "custom", TS: 1, Data: []map[string]any{row}})
		if err == nil {
			t.Errorf("accepted invalid command data: %#v", row)
		}
	}
}
