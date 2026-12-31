package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/web"
)

func TestGroupPlotValidation(t *testing.T) {
	group := graphGroup{"s", "g"}
	refs := map[graphGroup]string{group: "graph"}
	apps := map[string]any{"graphsrv": map[string]any{"graphs": map[string]any{
		"graph": map[string]any{"type": "multitarget"},
	}}}
	plots, warnings, err := groupPlots(apps, refs, nil, nil)
	if err != nil || len(warnings) != 0 || len(plots) != 1 || plots[0].Source != "s" || plots[0].Name != "g" ||
		plots[0].Field != "avg" || plots[0].GraphName != "graph" || plots[0].Presentation == nil || plots[0].Presentation.FormatY != "ms" {
		t.Fatalf("unexpected default plot: %#v %#v %v", plots, warnings, err)
	}

	graphs := apps["graphsrv"].(map[string]any)["graphs"].(map[string]any)
	graphs["graph"] = map[string]any{"type": "multitarget", "format_y": "unknown", "plot_y": "avg"}
	refs[graphGroup{"s", "g2"}] = "graph"
	plots, warnings, err = groupPlots(apps, refs, nil, nil)
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], `"format_y"`) ||
		len(plots) != 2 || !plots[0].LegacyUnsupported || !plots[1].LegacyUnsupported {
		t.Fatalf("expected one warning for ignored graph option: %#v %v", warnings, err)
	}
	delete(refs, graphGroup{"s", "g2"})
	graphs["graph"] = map[string]any{"type": "multitarget", "plot_y": 1}
	if _, _, err := groupPlots(apps, refs, nil, nil); err == nil {
		t.Fatal("expected invalid plot field error")
	}
	graphs["graph"] = map[string]any{"type": "mtr", "id_field": "host"}
	plots, warnings, err = groupPlots(apps, refs, nil, nil)
	if err != nil || len(warnings) != 0 || len(plots) != 1 || plots[0].Kind != "mtr" {
		t.Fatalf("unexpected MTR graph: %#v %#v %v", plots, warnings, err)
	}
	graphs["graph"] = map[string]any{"type": "network"}
	plots, warnings, err = groupPlots(apps, refs, nil, nil)
	if err != nil || len(plots) != 0 || len(warnings) != 1 || !strings.Contains(warnings[0], "unsupported") {
		t.Fatalf("unexpected unsupported graph handling: %#v %#v %v", plots, warnings, err)
	}
	delete(graphs, "graph")
	if _, _, err := groupPlots(apps, refs, nil, nil); err == nil {
		t.Fatal("expected missing graph error")
	}
	apps["graphsrv"].(map[string]any)["groups"] = map[string]any{"s": map[string]any{"config": 42}}
	if _, _, err := groupPlots(apps, refs, nil, nil); err == nil {
		t.Fatal("expected malformed group config error")
	}
}

func TestGroupInspectConfiguration(t *testing.T) {
	refs := map[graphGroup]string{{"logs", "service"}: "graph"}
	graphs := map[string]any{"graph": map[string]any{
		"type": "multitarget", "inspect": "no", "inspect_layout": "custom",
	}}
	apps := map[string]any{"graphsrv": map[string]any{"graphs": graphs}}
	plots, warnings, err := groupPlots(apps, refs, nil, nil)
	if err != nil || len(warnings) != 0 || len(plots) != 1 || !plots[0].DisableInspect || plots[0].InspectLayout != "custom" {
		t.Fatalf("unexpected inspect configuration: %#v %#v %v", plots, warnings, err)
	}
	graphs["graph"] = map[string]any{"type": "multitarget", "inspect": "maybe"}
	if _, _, err := groupPlots(apps, refs, nil, nil); err == nil {
		t.Fatal("expected invalid inspect error")
	}
	graphs["graph"] = map[string]any{"type": "multitarget", "inspect_layout": 3}
	if _, _, err := groupPlots(apps, refs, nil, nil); err == nil {
		t.Fatal("expected invalid inspect layout error")
	}
}

func TestLegacyGraphIntervals(t *testing.T) {
	node := map[string]any{"type": "multitarget", "sizes_x": []any{1500, 3000}}
	apps := map[string]any{"graphsrv": map[string]any{"graphs": map[string]any{"graph": node}}}
	plots, warnings, err := groupPlots(apps, map[graphGroup]string{{"s", "g"}: "graph"}, nil, nil)
	if err != nil || len(warnings) != 0 || len(plots) != 1 || plots[0].LegacyUnsupported ||
		len(plots[0].LegacyIntervals) != 2 || plots[0].LegacyIntervals[0] != 1500 || plots[0].LegacyIntervals[1] != 3000 {
		t.Fatalf("graph intervals: %#v %#v %v", plots, warnings, err)
	}
	for _, invalid := range []any{[]any{}, []any{999}, []any{3600001}, []any{1.5}, "3000", make([]any, 17)} {
		node["sizes_x"] = invalid
		if _, _, err := groupPlots(apps, map[graphGroup]string{{"s", "g"}: "graph"}, nil, nil); err == nil {
			t.Errorf("accepted invalid intervals: %#v", invalid)
		}
	}
	node["type"] = "smokestack"
	node["sizes_x"] = []any{1000, 3000}
	definitions := legacyGraphDefinitions(apps)
	if definitions["graph"].LegacyUnsupported || len(definitions["graph"].LegacyIntervals) != 2 {
		t.Fatalf("smokestack intervals: %#v", definitions["graph"])
	}
}

func TestLegacyGraphIntervalsYAML(t *testing.T) {
	config, err := os.ReadFile("../../examples/standalone_dns/config.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(config), "type: multitarget\n", "type: multitarget\n            sizes_x: [1500, 3000]\n", 1)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	graph := cfg.LegacyGraphs["multitarget"]
	if graph.LegacyUnsupported || len(graph.LegacyIntervals) != 2 || graph.LegacyIntervals[0] != 1500 || graph.LegacyIntervals[1] != 3000 {
		t.Fatalf("YAML intervals not retained: %+v", graph)
	}
}

func TestGraphPresentationValidation(t *testing.T) {
	refs := map[graphGroup]string{{"logs", "service"}: "graph"}
	node := map[string]any{
		"type": "multitarget", "format_y": ".2f bps",
		"popover": []any{map[string]any{"field": "bps", "label": "rate", "formatter": ".2f bps"}},
	}

	apps := map[string]any{"graphsrv": map[string]any{"graphs": map[string]any{"graph": node}}}
	plots, warnings, err := groupPlots(apps, refs, nil, nil)
	if err != nil || len(warnings) != 0 || len(plots) != 1 || plots[0].Presentation == nil ||
		plots[0].Presentation.FormatY != ".2f bps" || len(plots[0].Presentation.Popover) != 1 {
		t.Fatalf("unexpected presentation: %#v %#v %v", plots, warnings, err)
	}
	node["popover"] = []any{map[string]any{"field": "bps", "formatter": ".20f"}}
	plots, warnings, err = groupPlots(apps, refs, nil, nil)
	if err != nil || len(warnings) != 1 || !strings.Contains(warnings[0], `"popover"`) ||
		plots[0].Presentation == nil || plots[0].Presentation.HasPopover {
		t.Fatalf("unsupported formatter did not warn: %#v %#v %v", plots, warnings, err)
	}
	node["popover"] = []any{map[string]any{"label": "missing field"}}
	if _, _, err := groupPlots(apps, refs, nil, nil); err == nil {
		t.Fatal("expected invalid popover field error")
	}
}

func TestImplicitMultitargetGraph(t *testing.T) {
	apps := map[string]any{"graphsrv": map[string]any{"graphs": map[string]any{
		"multitarget": map[string]any{"type": "multitarget", "plot_y": "bps", "inspect": false},
		"custom":      map[string]any{"type": "multitarget", "plot_y": "other"},
	}}}
	targets := []web.Target{{Source: "logs", Host: "/log", Groups: []string{"default", "explicit"}}}
	refs := map[graphGroup]string{{"logs", "explicit"}: "custom"}
	plots, warnings, err := groupPlots(apps, refs, nil, targets)
	if err != nil || len(warnings) != 0 || len(plots) != 2 ||
		plots[0].Name != "default" || plots[0].Field != "bps" || !plots[0].DisableInspect ||
		plots[1].Name != "explicit" || plots[1].Field != "other" || plots[1].DisableInspect {
		t.Fatalf("unexpected default graph selection: %#v %#v %v", plots, warnings, err)
	}
}
