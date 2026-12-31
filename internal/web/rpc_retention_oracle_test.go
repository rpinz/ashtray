package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"testing"
)

func TestGraphsrvRetentionAgainstPython(t *testing.T) {
	python := os.Getenv("PYTHON_VODKA")
	if python == "" {
		t.Skip("set PYTHON_VODKA to a Python with Vodka and graphsrv installed")
	}
	const script = `
import json
import vodka.storage
from vodka.data.handlers import IndexHandler, StorageHandler
from graphsrv import group
from graphsrv.application import GraphServ
idx = IndexHandler({"index": "host"}, "p")
store = StorageHandler({"container": "list", "limit": 2}, "p")
group.add("p", "g", targets={"a": {}, "b": {}})
for ts, rows in [(1, [{"host":"a","loss":1.0}, {"host":"b","loss":1.0}]),
                 (2, [{"host":"a","loss":1.0,"tag":1}, {"host":"a","loss":1.0,"tag":2}, {"host":"a","loss":1.0,"tag":3}]),
                 (3, [{"host":"a","loss":1.0}])]:
    store(idx({"ts": ts, "data": rows}))
class Source:
    def data(self, source):
        return group.get_from_path(source)[0]
source = Source()
targets, data = [], []
GraphServ.collect_targets(source, targets, "p.g")
GraphServ.collect_graph_data(source, data, ["all"], "p.g")
print(json.dumps({"targets": targets, "data": data}))
`
	cmd := exec.Command(python, "-c", script)
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("Python graphsrv oracle: %v", err)
	}
	var oracle struct {
		Targets []string           `json:"targets"`
		Data    [][]map[string]any `json:"data"`
	}
	if err := json.Unmarshal(output, &oracle); err != nil {
		t.Fatal(err)
	}
	d, _ := NewDashboard(2)
	d.ConfigureTargets([]Target{{Source: "p", Host: "a", Groups: []string{"g"}}, {Source: "p", Host: "b", Groups: []string{"g"}}})
	for _, msg := range []Message{
		{Type: "fping", Source: "p", TS: 1, Data: []map[string]any{{"host": "a", "loss": 1.0}, {"host": "b", "loss": 1.0}}},
		{Type: "fping", Source: "p", TS: 2, Data: []map[string]any{{"host": "a", "loss": 1.0, "tag": 1}, {"host": "a", "loss": 1.0, "tag": 2}, {"host": "a", "loss": 1.0, "tag": 3}}},
		{Type: "fping", Source: "p", TS: 3, Data: []map[string]any{{"host": "a", "loss": 1.0}}},
	} {
		if err := d.Emit(msg); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		path string
		want any
	}{
		{"/targets?source=p.g", &oracle.Targets},
		{"/graph_data?source=p.g&targets=all", &oracle.Data},
	} {
		r := httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, tc.path, nil))
		var response struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		want, err := json.Marshal(tc.want)
		if err != nil {
			t.Fatal(err)
		}
		var gotValue, wantValue any
		if json.Unmarshal(response.Data, &gotValue) != nil || json.Unmarshal(want, &wantValue) != nil || !reflect.DeepEqual(gotValue, wantValue) {
			t.Fatalf("%s: Go %s, Python %s", tc.path, response.Data, want)
		}
	}
}
