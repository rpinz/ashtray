package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSmokeLayoutGraphValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "layouts.yml")
	content := `layouts:
  detail:
    type: custom
    layout:
      - height: 50
        cols: [{width: 12, graph: {config: smoke, fit: "yes", targets: all}}]
`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		node map[string]any
		want string
	}{
		{"host", map[string]any{"type": "smoke", "id_field": "host"}, ""},
		{"path", map[string]any{"type": "smoke", "id_field": "path"}, "requires host id_field"},
		{"plot", map[string]any{"type": "smoke", "plot_y": "avg"}, "does not support plot_y"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			apps := map[string]any{"graphsrv": map[string]any{
				"layout_config_file": path, "graphs": map[string]any{"smoke": tc.node},
			}}
			layout, err := dashboardLayout(apps)
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("wanted %q, got %v", tc.want, err)
				}
				return
			}
			if err != nil || len(layout.Rows) != 1 || len(layout.Rows[0].Columns) != 1 ||
				layout.Rows[0].Columns[0].Kind != "smoke" || layout.Rows[0].Columns[0].Field != "" {
				t.Fatalf("unexpected layout %#v: %v", layout, err)
			}
		})
	}
}
