package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/web"
)

func TestLogparseManualGroup(t *testing.T) {
	cfg, err := LoadConfig("../../examples/geth")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Targets) != 1 || cfg.Targets[0].Source != "geth" ||
		cfg.Targets[0].Host != "/home/dev/geth.log" || len(cfg.Targets[0].Groups) != 1 ||
		cfg.Targets[0].Groups[0] != "test" {
		t.Fatalf("unexpected target metadata: %#v", cfg.Targets)
	}
	dashboard, _ := web.NewDashboard(cfg.Limit)
	dashboard.ConfigureTargets(cfg.Targets)
	dashboard.ConfigureGroupPlots(cfg.GroupPlots)
	dashboard.ConfigureLegacyGraphs(cfg.LegacyGraphs)
	if err := dashboard.Emit(message.Message{Type: "logparse", Source: "geth", TS: 42, Data: []map[string]any{
		{"path": "/home/dev/geth.log", "bps": 2.0, "avg": 8.0, "blocks": 30, "elapsed": 1.5, "messages": 5},
	}}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	if !strings.Contains(r.Body.String(), "Groups: test") || strings.Contains(r.Body.String(), `group=test`) {
		t.Fatalf("missing log group: %s", r.Body)
	}
	r = httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/fragments/targets", nil))
	for _, value := range []string{"Scale: 0.00bps", "2.00bps", "blocks p/s: 2.00bps", "blocks: 30", "elapsed: 1.50s", "segments: 5"} {
		if !strings.Contains(r.Body.String(), value) {
			t.Errorf("missing graph value %q: %s", value, r.Body)
		}
	}
	r = httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?source=geth&group=test", nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "/home/dev/geth.log / bps") ||
		strings.Contains(r.Body.String(), "/home/dev/geth.log / blocks") {
		t.Fatalf("default graph field was not applied: %d %s", r.Code, r.Body)
	}
	r = httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/graph?source=geth.test&config=geth&type=multitarget&targets=all", nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "config=geth") {
		t.Fatalf("named graph script: %d %s", r.Code, r.Body)
	}
	for _, hx := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodGet, "/legacy-graph-view?source=geth.test&config=geth&type=multitarget&targets=all", nil)
		if hx {
			req.Header.Set("HX-Request", "true")
		}
		r = httptest.NewRecorder()
		dashboard.Handler().ServeHTTP(r, req)
		body := r.Body.String()
		if r.Code != http.StatusOK || !strings.Contains(body, "2.00bps") ||
			!strings.Contains(body, "blocks p/s: 2.00bps") || strings.Contains(body, "/home/dev/geth.log / blocks") {
			t.Fatalf("named graph (HX=%v): %d %s", hx, r.Code, body)
		}
		if !hx && !strings.Contains(body, "config=geth") {
			t.Fatalf("named graph refresh lost config: %s", body)
		}
		r = httptest.NewRecorder()
		dashboard.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/legacy-graph-view?source=geth.test&config=multitarget&type=multitarget&targets=all", nil))
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "8.00ms") || strings.Contains(r.Body.String(), "2.00bps") {
			t.Fatalf("non-default named graph: %d %s", r.Code, r.Body)
		}
	}
}

func TestManualGroupValidation(t *testing.T) {
	for _, cfg := range []map[string]any{
		{"group": "invalid", "host": "h"},
		{"group": "a.b.c", "host": "h"},
		{"group": "a.b", "group_field": "path"},
	} {
		if _, err := manualTarget(cfg); err == nil {
			t.Errorf("expected error for %#v", cfg)
		}

	}
	target, err := manualTarget(map[string]any{"group": "other.group", "host": "h"})
	if err != nil || target.Source != "other" || target.Host != "h" || target.Groups[0] != "group" {
		t.Fatalf("unexpected group target %#v: %v", target, err)
	}
}

func TestLegacyProbeGroupsHaveStableHostOrder(t *testing.T) {
	config := map[string]any{
		"z":      map[string]any{"hosts": []any{"z-host"}},
		"a":      map[string]any{"hosts": []any{"a-host"}},
		"groups": []any{map[string]any{"name": "explicit", "hosts": []any{"explicit-host"}}},
	}

	for i := 0; i < 50; i++ {
		hosts, err := parseHosts(config)
		if err != nil || len(hosts) != 3 || hosts[0] != "a-host" || hosts[1] != "z-host" || hosts[2] != "explicit-host" {
			t.Fatalf("unstable host order %v: %v", hosts, err)
		}
	}
}

func TestStandaloneConfiguredGroupsAndProbeOverrides(t *testing.T) {
	dir := t.TempDir()
	config := `probes:
  - name: ping
    type: fping
    output: [vodka]
    groups: [{name: public, hosts: [{host: localhost, name: Probe, color: red}]}, {name: empty, hosts: []}]
plugins:
  - name: vodka
    type: vodka
    apps:
      graphsrv:
        groups:
          ping:
            config: {default_graph: loss}
            public: {discarded: {}}
            empty: {discarded: {}}
            other: {localhost: {name: Local, color: blue}}
        graphs:
          loss: {type: multitarget, plot_y: loss}
`
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Targets) != 1 || cfg.Targets[0].Host != "localhost" || cfg.Targets[0].Name != "Probe" ||
		!containsGroup(cfg.Targets[0].Groups, "public") || !containsGroup(cfg.Targets[0].Groups, "other") {
		t.Fatalf("unexpected merged targets: %#v", cfg.Targets)
	}
	if len(cfg.GroupPlots) != 1 || cfg.GroupPlots[0].Source != "ping" ||
		cfg.GroupPlots[0].Name != "other" || cfg.GroupPlots[0].Field != "loss" {
		t.Fatalf("unexpected group plot overrides: %#v", cfg.GroupPlots)
	}
	d, _ := web.NewDashboard(2)
	d.ConfigureTargets(cfg.Targets)
	d.ConfigureGroupPlots(cfg.GroupPlots)
	if err := d.Emit(message.Message{Type: "fping", Source: "ping", TS: 42, Data: []map[string]any{{"host": "localhost", "loss": 1.0}}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ group, name, color, other string }{
		{"public", "Probe", "red", "Local"}, {"other", "Local", "blue", "Probe"},
	} {
		r := httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?source=ping&group="+tc.group, nil))
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), tc.name) ||
			!strings.Contains(r.Body.String(), "--target-color: "+tc.color) || strings.Contains(r.Body.String(), tc.other) {
			t.Errorf("%s metadata: %d %s", tc.group, r.Code, r.Body)
		}
	}
}

func TestDistributedGroupMetadataCanDiffer(t *testing.T) {
	apps := map[string]any{"graphsrv": map[string]any{"groups": map[string]any{
		"p": map[string]any{
			"a": map[string]any{"h": map[string]any{"name": "First", "color": "red"}},
			"b": map[string]any{"h": map[string]any{"name": "Second", "color": "blue"}},
		},
	}}}
	targets, err := distributedTargets(apps)
	if err != nil || len(targets) != 1 || targets[0].GroupDetails["a"].Name != "First" ||
		targets[0].GroupDetails["b"].Color != "blue" {
		t.Fatalf("unexpected distributed metadata: %#v %v", targets, err)
	}
}
