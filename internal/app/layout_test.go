package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/web"
)

func TestCustomLayoutExample(t *testing.T) {
	layoutPath, err := filepath.Abs("../../examples/custom_layout/layouts.yaml")
	if err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile("../../examples/custom_layout/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	configText := strings.Replace(string(config), "examples/custom_layout/layouts.yaml", layoutPath, 1)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(configText), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Layout == nil || cfg.layoutReload == nil || cfg.Layout.IndexColumns != 3 || len(cfg.Layout.Rows) != 3 {
		t.Fatalf("unexpected layout: %#v", cfg.Layout)
	}
	if graph := cfg.LegacyGraphs["smokestack"]; graph.Kind != "smokestack" || graph.LegacyUnsupported {
		t.Fatalf("unexpected custom-layout smokestack: %#v", graph)
	}
	d, err := web.NewDashboard(cfg.Limit)
	if err != nil {
		t.Fatal(err)
	}
	d.ConfigureTargets(cfg.Targets)
	d.ConfigureLayout(cfg.Layout)
	if err := d.Emit(message.Message{Type: "fping", Source: "latency", TS: 42, Data: []map[string]any{
		{"host": "8.8.8.8", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	handler := d.Handler()
	r := httptest.NewRecorder()
	handler.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/", nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `--group-columns: 3`) ||
		!strings.Contains(r.Body.String(), `href="/group?source=latency&amp;group=public_dns"`) {
		t.Fatalf("unexpected index: %d %s", r.Code, r.Body.String())
	}
	query := url.Values{"source": {"latency"}, "group": {"public_dns"}}
	r = httptest.NewRecorder()
	handler.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?"+query.Encode(), nil))
	body := r.Body.String()
	if r.Code != http.StatusOK || strings.Count(body, `class="layout-panel"`) != 5 ||
		strings.Count(body, `aria-label="Latency history for 8.8.8.8"`) != 1 ||
		!strings.Contains(body, `--column-width: 6`) || !strings.Contains(body, `--row-height: 50vh`) ||
		!strings.Contains(body, `hx-get="/fragments/group?source=latency&amp;group=public_dns"`) {
		t.Fatalf("unexpected detail: %d %s", r.Code, body)
	}
	query.Set("group", "unknown")
	r = httptest.NewRecorder()
	handler.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?"+query.Encode(), nil))
	if r.Code != http.StatusNotFound {
		t.Fatalf("unknown group status = %d", r.Code)
	}
}

func TestDistributedCustomLayout(t *testing.T) {
	layoutPath, err := filepath.Abs("../../examples/custom_layout/layouts.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	config := fmt.Sprintf(`data:
  - type: fping
    handlers: [{type: store, container: list, limit: 5}]
apps:
  graphsrv:
    layout_config_file: %q
    graphs:
      multitarget: {type: multitarget, id_field: host, plot_y: avg, format_y: ms}
      smokestack: {type: smokestack, id_field: host, plot_y: avg}
plugins:
  - {name: receiver, type: zeromq_probe, data: fping, bind: "tcp://127.0.0.1:6021"}
  - {name: http, type: flask}
`, layoutPath)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadDashboardConfig(dir)
	if err != nil || cfg.Layout == nil || cfg.layoutReload == nil || len(cfg.Layout.Rows) != 3 {
		t.Fatalf("distributed layout: %#v, %v", cfg.Layout, err)
	}
}

func TestLayoutReloadAndRecovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "layouts.yml")
	content := func(grid string) []byte {
		return []byte(fmt.Sprintf(`layouts:
  index: {type: index, title: "Grid %s", grid: %s, graph: {config: multitarget, fit: "yes", targets: all}}
`, grid, grid))
	}
	write := func(data []byte, seconds int) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Unix(int64(1700000000+seconds), 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	write(content("2x2"), 0)
	apps := map[string]any{"graphsrv": map[string]any{
		"layout_config_file": path,
		"graphs": map[string]any{
			"multitarget": map[string]any{"type": "multitarget"},
		},
	}}
	layout, err := dashboardLayout(apps)
	if err != nil {
		t.Fatal(err)
	}
	dashboard, _ := web.NewDashboard(5)
	dashboard.ConfigureLayout(layout)
	handler := layoutHandler(dashboard, newLayoutReloader(apps))
	check := func(target string, status int, contains string) {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, target, nil))
		if response.Code != status || !strings.Contains(response.Body.String(), contains) {
			t.Fatalf("%s: unexpected response %d: %s", target, response.Code, response.Body.String())
		}
	}
	check("/fragments/targets", http.StatusOK, "--group-columns: 2")
	write(content("4x2"), 1)
	check("/", http.StatusOK, "--group-columns: 4")
	check("/fragments/targets", http.StatusOK, `hx-swap-oob="true">Grid 4x2</h1>`)
	write(content("invalid"), 2)
	check("/fragments/targets", http.StatusOK, "--group-columns: 4")
	check("/static/dashboard.css", http.StatusOK, ".group")
	write(content("3x2"), 3)
	check("/fragments/targets", http.StatusOK, "--group-columns: 3")
	if err := dashboard.Emit(web.Message{Type: "fping", Source: "test", TS: 42, Data: []map[string]any{
		{"host": "first", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0},
		{"host": "second", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0},
	}}); err != nil {
		t.Fatal(err)
	}
	write(content("1x1"), 4)
	check("/live", http.StatusOK, "Next measurements")
	write(content("3x2"), 5)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/live", nil))
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "Next measurements") ||
		!strings.Contains(response.Body.String(), "first") || !strings.Contains(response.Body.String(), "second") {
		t.Fatalf("live layout refresh: %d %s", response.Code, response.Body)
	}
}

func TestLayoutRejectsUnsupportedGraphs(t *testing.T) {
	path, err := filepath.Abs("../../examples/custom_layout/layouts.yaml")
	if err != nil {
		t.Fatal(err)
	}

	apps := map[string]any{"graphsrv": map[string]any{
		"layout_config_file": path,
		"graphs": map[string]any{
			"multitarget": map[string]any{"type": "multitarget", "plot_y": 42},
			"smokestack":  map[string]any{"type": "smokestack"},
		},
	}}
	if _, err := dashboardLayout(apps); err == nil || !strings.Contains(err.Error(), "invalid plot_y") {
		t.Fatalf("expected unsupported graph error, got %v", err)
	}
}

func TestCustomLayoutGraphIntervals(t *testing.T) {
	path, err := filepath.Abs("../../examples/custom_layout/layouts.yaml")
	if err != nil {
		t.Fatal(err)
	}
	graphs := map[string]any{
		"multitarget": map[string]any{"type": "multitarget", "sizes_x": []any{1500, 3000}},
		"smokestack":  map[string]any{"type": "smokestack", "sizes_x": []any{5000}},
	}
	apps := map[string]any{"graphsrv": map[string]any{"layout_config_file": path, "graphs": graphs}}
	layout, err := dashboardLayout(apps)
	if err != nil || layout.Rows[0].Columns[0].RefreshInterval != 1500 ||
		layout.Rows[1].Columns[0].RefreshInterval != 5000 {
		t.Fatalf("custom layout intervals: %#v %v", layout, err)
	}
	graphs["smokestack"].(map[string]any)["sizes_x"] = []any{999}
	if _, err := dashboardLayout(apps); err == nil || !strings.Contains(err.Error(), "sizes_x") {
		t.Fatalf("invalid custom layout interval: %v", err)
	}
}

func TestCustomLayoutGraphPresentations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "layouts.yml")
	layout := `layouts:
  detail:
    type: custom
    layout:
      - height: 50
        cols:
          - width: 6
            graph: {config: rate, fit: "yes", targets: all}
          - width: 6
            graph: {config: time, fit: "yes", targets: all}
`
	if err := os.WriteFile(path, []byte(layout), 0600); err != nil {
		t.Fatal(err)
	}
	apps := map[string]any{"graphsrv": map[string]any{
		"layout_config_file": path,
		"graphs": map[string]any{
			"rate": map[string]any{"type": "multitarget", "plot_y": "bps", "format_y": ".2f bps",
				"popover": []any{map[string]any{"field": "bps", "label": "rate", "formatter": ".2f bps"}}},
			"time": map[string]any{"type": "multitarget", "plot_y": "bps", "format_y": ".1f s"},
		},
	}}
	configured, err := dashboardLayout(apps)
	if err != nil {
		t.Fatal(err)
	}
	dashboard, _ := web.NewDashboard(2)
	dashboard.ConfigureTargets([]web.Target{{Source: "logs", Host: "/log", Groups: []string{"service"}}})
	dashboard.ConfigureLayout(configured)
	configured.Rows[0].Columns[0].Presentation.Popover[0].Label = "mutated"
	if err := dashboard.Emit(message.Message{Type: "logparse", Source: "logs", TS: 42, Data: []map[string]any{
		{"path": "/log", "bps": 2.0},
	}}); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/group?source=logs&group=service", nil))
	for _, want := range []string{"Scale: 0.00bps", "2.00bps", "rate: 2.00bps", "Scale: 0.0s", "2.0s"} {
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), want) {
			t.Errorf("missing %q: %d %s", want, response.Code, response.Body)
		}
	}
}

func TestDistributedDefaultGraphField(t *testing.T) {
	dir := t.TempDir()
	config := `data:
  - type: logparse
    handlers: [{type: store, limit: 5}]
apps:
  graphsrv:
    groups:
      logs:
        config: {default_graph: throughput}
        service: {/tmp/log: {}}
    graphs:
      throughput: {type: multitarget, plot_y: bps, id_field: path}
plugins:
  - {name: receiver, type: zeromq_probe, data: logparse, data_id: logs, bind: "tcp://127.0.0.1:6021"}
  - {name: http, type: flask}
`
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadDashboardConfig(dir)
	if err != nil || len(cfg.GroupPlots) != 1 || cfg.GroupPlots[0].Source != "logs" ||
		cfg.GroupPlots[0].Name != "service" || cfg.GroupPlots[0].Field != "bps" {
		t.Fatalf("unexpected distributed graph config: %#v, %v", cfg.GroupPlots, err)
	}
}

func TestDifferentDashboardHistoryLimits(t *testing.T) {
	dir := t.TempDir()
	config := `data:
  - type: fping
    handlers: [{type: store, limit: 3}]
  - type: logparse
    handlers: [{type: store, limit: 7}]
plugins:
  - {name: ping, type: zeromq_probe, data: fping, bind: "tcp://127.0.0.1:6021"}
  - {name: log, type: zeromq_probe, data: logparse, bind: "tcp://127.0.0.1:6022"}
  - {name: http, type: flask}
`
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadDashboardConfig(dir)
	if err != nil || cfg.HistoryLimits["fping"] != 3 || cfg.HistoryLimits["logparse"] != 7 {
		t.Fatalf("unexpected limits %#v: %v", cfg.HistoryLimits, err)
	}
}

func TestStandaloneDifferentDashboardHistoryLimits(t *testing.T) {
	dir := t.TempDir()
	config := `probes:
  - name: ping
    type: fping
    output: [vodka]
    groups: [{name: hosts, hosts: [localhost]}]
  - name: log
    type: logparse
    output: [vodka]
    path: /tmp/log
    fields: {value: {type: int, parser: "value=(\\d+)"}}
plugins:
  - name: vodka
    type: vodka
    data:
      - {type: fping, handlers: [{type: store, limit: 3}]}
      - {type: logparse, handlers: [{type: store, limit: 7}]}
`
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil || cfg.HistoryLimits["fping"] != 3 || cfg.HistoryLimits["logparse"] != 7 {
		t.Fatalf("unexpected limits %#v: %v", cfg.HistoryLimits, err)
	}
}

func TestPartialLayoutUsesDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "layouts.yml")
	graphs := map[string]any{
		"multitarget": map[string]any{"type": "multitarget"},
	}
	for _, tc := range []struct {
		content      string
		wantColumns  int
		wantRowCount int
	}{
		{"layouts: {}\n", 3, 2},
		{`layouts:
  index: {type: index, grid: 2x2, graph: {config: multitarget, fit: "yes", targets: all}}
`, 2, 2},
		{`layouts:
  detail:
    type: custom
    layout:
      - height: 50
        cols: [{width: 12, graph: {config: multitarget, fit: "yes", targets: all}}]
`, 3, 1},
	} {
		if err := os.WriteFile(path, []byte(tc.content), 0600); err != nil {
			t.Fatal(err)
		}
		layout, err := dashboardLayout(map[string]any{"graphsrv": map[string]any{"layout_config_file": path, "graphs": graphs}})
		if err != nil || layout.IndexColumns != tc.wantColumns || len(layout.Rows) != tc.wantRowCount {
			t.Fatalf("unexpected partial layout %#v: %v", layout, err)
		}
	}
}

func TestCustomLayoutMultitargetFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "layouts.yml")
	content := `layouts:
  index: {type: index, title: "Overview <live>", grid: 3x3, graph: {config: avg, fit: "yes", targets: all}}
  detail:
    type: custom
    title: Detail
    layout:
      - height: 50
        cols:
          - {width: 4, graph: {config: avg, fit: "yes", targets: all}}
          - {width: 4, graph: {config: loss, fit: "yes", targets: all}}
          - {width: 4, graph: {config: smokeloss, fit: "yes", targets: all}}
  compact:
    type: custom
    title: "Compact <graphs>"
    layout:
      - height: 20.5
        cols:
          - {width: 12, graph: {config: loss, fit: "yes", targets: all, id: compact-loss}}
  routes:
    type: custom
    layout:
      - height: 25
        cols:
          - {width: 12, graph: {config: route, fit: "yes", targets: all}}
`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}

	apps := map[string]any{"graphsrv": map[string]any{
		"layout_config_file": path,
		"graphs": map[string]any{
			"avg":       map[string]any{"type": "multitarget", "plot_y": "avg"},
			"loss":      map[string]any{"type": "multitarget", "plot_y": "loss"},
			"smokeloss": map[string]any{"type": "smokestack", "plot_y": "loss"},
			"route":     map[string]any{"type": "mtr", "id_field": "host"},
		},
	}}
	layout, err := dashboardLayout(apps)
	if err != nil {
		t.Fatal(err)
	}
	if layout.Named["routes"][0].Columns[0].Kind != "mtr" {
		t.Fatalf("MTR layout not configured: %#v", layout.Named["routes"])
	}
	d, _ := web.NewDashboard(5)
	d.ConfigureTargets([]web.Target{{Source: "p", Host: "h", Groups: []string{"g"}}})
	d.ConfigureGroupPlots([]web.GroupPlot{{Source: "p", Name: "g", Field: "loss"}})
	d.ConfigureLayout(layout)
	layout.Named["compact"][0].Columns[0].Name = "changed"
	layout.NamedTitles["compact"] = "changed"
	for i, row := range []map[string]any{
		{"host": "h", "avg": 10.0, "min": 8.0, "max": 12.0, "loss": 0.25},
		{"host": "h", "loss": 1.0},
	} {
		if err := d.Emit(message.Message{Type: "fping", Source: "p", TS: float64(i), Data: []map[string]any{row}}); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/", nil))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `id="dashboard-title">Overview &lt;live&gt;</h1>`) {
		t.Fatalf("unexpected index title: %d %s", r.Code, r.Body.String())
	}
	r = httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/group?source=p&group=g", nil))
	body := r.Body.String()
	if r.Code != http.StatusOK || !strings.Contains(body, `id="dashboard-title">Detail</h1>`) || !strings.Contains(body, "Field: avg") || !strings.Contains(body, "Field: loss") ||
		!strings.Contains(body, `points="0.00,5.00"`) || !strings.Contains(body, `points="0.00,72.50 300.00,5.00"`) ||
		!strings.Contains(body, ">1</strong> loss") {
		t.Fatalf("unexpected custom graphs: %d %s", r.Code, body)
	}
	for _, path := range []string{
		"/view/compact/p.g",
		"/?layout=compact&source=p.g",
		"/fragments/group?layout=compact&source=p&group=g",
	} {
		r = httptest.NewRecorder()
		d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
		body := r.Body.String()
		if r.Code != http.StatusOK || !strings.Contains(body, "compact-loss") || !strings.Contains(body, "--row-height: 20.5vh") ||
			strings.Contains(body, "Field: avg") || !strings.Contains(body, `points="0.00,72.50 300.00,5.00"`) {
			t.Errorf("%s: unexpected named layout: %d %s", path, r.Code, body)
		}
		if !strings.HasPrefix(path, "/fragments/") && !strings.Contains(body, "&amp;layout=compact") {
			t.Errorf("%s: refresh did not retain the layout: %s", path, body)
		}
		if !strings.HasPrefix(path, "/fragments/") && !strings.Contains(body, `id="dashboard-title">Compact &lt;graphs&gt;</h1>`) {
			t.Errorf("%s: missing named layout title: %s", path, body)
		}
		if strings.HasPrefix(path, "/fragments/") && !strings.Contains(body, `hx-swap-oob="true">Compact &lt;graphs&gt;</h1>`) {
			t.Errorf("%s: missing live title update: %s", path, body)
		}
	}
	r = httptest.NewRecorder()
	d.Handler().ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/view/missing/p.g", nil))
	if r.Code != http.StatusNotFound {
		t.Fatalf("unknown layout status: %d", r.Code)
	}
}
