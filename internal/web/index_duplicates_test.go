package web

import "testing"

func TestDuplicateIndexedRowsDoNotKeepEarlierMetrics(t *testing.T) {
	d, _ := NewDashboard(2)
	if err := d.Emit(Message{Type: "logparse", Source: "logs", TS: 1, Data: []map[string]any{
		{"path": "/log", "first": 1}, {"path": "/log", "second": 2},
	}}); err != nil {
		t.Fatal(err)
	}
	if len(d.targets[targetKey{source: "logs", host: "/log", metric: "first"}]) != 0 ||
		len(d.targets[targetKey{source: "logs", host: "/log", metric: "second"}]) != 1 {
		t.Fatal("duplicate log row retained metrics from the replaced row")
	}
	if err := d.Emit(Message{Type: "fping_mtr", Source: "routes", TS: 1, Data: []map[string]any{
		{"host": "target", "hops": []string{"old"}, "data": map[string]any{"old": map[string]any{"host": "old", "loss": 1.0}}},
		{"host": "target", "hops": []string{"new"}, "data": map[string]any{"new": map[string]any{"host": "new", "loss": 1.0}}},
	}}); err != nil {
		t.Fatal(err)
	}
	if len(d.targets[targetKey{source: "routes", host: "old", route: "target"}]) != 0 ||
		len(d.targets[targetKey{source: "routes", host: "new", route: "target"}]) != 1 {
		t.Fatal("duplicate route retained hops from the replaced row")
	}
}
