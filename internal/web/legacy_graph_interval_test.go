package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestLegacyGraphRefreshInterval(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureTargets([]Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	intervals := []int{1500, 3000}
	d.ConfigureLegacyGraphs(map[string]GroupPlot{
		"custom": {GraphName: "custom", Field: "avg", LegacyIntervals: intervals},
	})
	intervals[0] = 999
	for _, tc := range []struct {
		query, size, trigger string
	}{
		{"config=custom", "1500", "1500ms"},
		{"config=custom&size=3000", "3000", "3s"},
		{"config=custom&size=999", "1500", "1500ms"},
		{"size=1500", "3000", "3s"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			r := httptest.NewRecorder()
			d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/graph?source=p.g&targets=all&"+tc.query, nil))
			match := regexp.MustCompile(`frame\.src=("(?:[^"\\]|\\.)*")`).FindStringSubmatch(r.Body.String())
			if r.Code != http.StatusOK || len(match) != 2 {
				t.Fatalf("graph script: %d %s", r.Code, r.Body)
			}
			var path string
			if err := json.Unmarshal([]byte(match[1]), &path); err != nil {
				t.Fatal(err)
			}
			parsed, err := url.Parse(path)
			if err != nil || parsed.Query().Get("size") != tc.size {
				t.Fatalf("graph size: %s (%v)", path, err)
			}
			page := httptest.NewRecorder()
			d.Handler().ServeHTTP(page, httptest.NewRequest(http.MethodGet, path, nil))
			if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `hx-trigger="every `+tc.trigger+`"`) ||
				!strings.Contains(page.Body.String(), "size="+tc.size) {
				t.Fatalf("graph refresh: %d %s", page.Code, page.Body)
			}
		})
	}
	for _, path := range []string{
		"/graph?source=p.g&targets=all&size=invalid",
		"/legacy-graph-view?source=p.g&size=invalid",
	} {
		r := httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
		if r.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", path, r.Code)
		}
	}
}

func TestLegacyGraphIntervalAgainstPython(t *testing.T) {
	python := os.Getenv("PYTHON_VODKA")
	if python == "" {
		t.Skip("set PYTHON_VODKA to a Python with Vodka and graphsrv installed")
	}

	const script = `
import json
from flask import Flask
import graphsrv.group
from graphsrv.application import GraphServ
graphsrv.group.get_config_from_path = lambda source: {"targets": {}}
class WSGI:
    def request_env(self, **kwargs): return kwargs
class Server:
    config = {"graphs": {"custom": {"type": "multitarget", "sizes_x": [1500, 3000]}}}
    wsgi_plugin = WSGI()
    def data_type(self, source): return "fping"
    def plot_config(self, config): return {}
    def sync_layout_config(self): pass
    def render(self, template, env): return env
app = Flask(__name__)
result = []
for query in ["config=custom", "config=custom&size=3000", "config=custom&size=999", "size=1500"]:
    with app.test_request_context("/graph?source=p.g&targets=all&" + query):
        result.append(GraphServ.graph_view(Server())["tickSize"])
print("INTERVALS:" + json.dumps(result))
`
	output, err := exec.Command(python, "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("Graphsrv interval oracle: %v: %s", err, output)
	}
	var expected []int
	marker := strings.LastIndex(string(output), "INTERVALS:")
	if marker < 0 {
		t.Fatalf("Graphsrv oracle produced no result: %s", output)
	}
	if err := json.Unmarshal(output[marker+len("INTERVALS:"):], &expected); err != nil {
		t.Fatalf("invalid Graphsrv oracle result: %v: %s", err, output)
	}
	for i, raw := range []string{"", "3000", "999", "1500"} {
		var intervals []int
		if i < 3 {
			intervals = []int{1500, 3000}
		}
		got, err := legacyGraphInterval(raw, intervals)
		if err != nil || len(expected) != 4 || got != expected[i] {
			t.Fatalf("size %s: Go %s, Python %v (%v)", raw, strconv.Itoa(got), expected, err)
		}
	}
}
