package app

import "testing"

func TestLegacyGraphDefinitions(t *testing.T) {
	apps := map[string]any{"graphsrv": map[string]any{"graphs": map[string]any{
		"alternate": map[string]any{"type": "multitarget", "plot_y": "bps", "format_y": ".2f bps"},
		"bad":       map[string]any{"type": "multitarget", "plot_y": 1},
		"unknown":   map[string]any{"type": "custom"},
		"extra":     map[string]any{"type": "multitarget", "unknown_option": true},
		"stack":     map[string]any{"type": "smokestack", "id_field": "host", "plot_y": "avg"},
		"badstack":  map[string]any{"type": "smokestack", "plot_y": "other"},
	}}}
	graphs := legacyGraphDefinitions(apps)
	if len(graphs) != 6 || graphs["alternate"].LegacyUnsupported || graphs["alternate"].Field != "bps" ||
		graphs["alternate"].Presentation == nil || graphs["alternate"].Presentation.FormatY != ".2f bps" {
		t.Fatalf("unexpected named graphs: %#v", graphs)
	}
	if graphs["stack"].LegacyUnsupported || graphs["stack"].Kind != "smokestack" {
		t.Fatalf("unexpected smokestack graph: %#v", graphs["stack"])
	}
	for _, name := range []string{"bad", "unknown", "extra", "badstack"} {
		if !graphs[name].LegacyUnsupported {
			t.Errorf("unsupported graph %q accepted: %#v", name, graphs[name])
		}
	}
}
