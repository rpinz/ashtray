package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/web"
)

func TestConfigLayoutReloadTransactional(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	first := filepath.Join(dir, "first.yaml")
	second := filepath.Join(dir, "second.yaml")
	layout := func(columns int) []byte {
		return []byte(fmt.Sprintf(`layouts:
  index: {type: index, title: Grid, grid: %dx2, graph: {config: multitarget, fit: "yes", targets: all}}
`, columns))
	}

	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(first, layout(2))
	write(second, layout(4))
	template, err := os.ReadFile("../../examples/custom_layout/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	config := func(path string) []byte {
		return []byte(strings.Replace(string(template), "examples/custom_layout/layouts.yaml", path, 1))
	}
	write(configPath, config(first))
	current, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	dashboard, err := web.NewDashboard(current.Limit)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.ConfigureLayout(current.Layout)
	control := &layoutController{dashboard: dashboard, reloader: current.layoutReload}
	handler := control.handler()
	check := func(columns int) {
		t.Helper()
		r := httptest.NewRecorder()
		handler.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/", nil))
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), fmt.Sprintf("--group-columns: %d", columns)) {
			t.Fatalf("layout %d: status %d, body %s", columns, r.Code, r.Body.String())
		}
	}
	check(2)

	write(configPath, []byte("probes: ["))
	if _, err := LoadConfig(dir); err == nil {
		t.Fatal("invalid configuration accepted")
	}
	check(2)

	write(configPath, append(config(second), []byte("\nashtray: {unexpected: true}\n")...))
	changed, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := control.replace(context.Background(), current, changed); err == nil {
		t.Fatal("unrelated change accepted")
	}
	check(2)

	write(configPath, config(second))
	candidate, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	write(second, []byte("invalid: ["))
	if err := control.replace(context.Background(), current, candidate); err == nil {
		t.Fatal("invalid replacement accepted")
	}
	check(2)

	write(second, layout(4))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := control.replace(ctx, current, candidate); err == nil {
		t.Fatal("cancelled replacement accepted")
	}
	check(2)
	if err := control.replace(context.Background(), current, candidate); err != nil {
		t.Fatal(err)
	}
	check(4)
	loaded, err := os.Stat(second)
	if err != nil {
		t.Fatal(err)
	}
	write(second, []byte("invalid: ["))
	check(4)
	write(second, layout(2))
	if err := os.Chtimes(second, loaded.ModTime(), loaded.ModTime()); err != nil {
		t.Fatal(err)
	}
	check(2)
	removed := strings.Replace(string(config(second)), "        layout_config_file: "+second+"\n", "", 1)
	write(configPath, []byte(removed))
	defaults, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := control.replace(context.Background(), candidate, defaults); err != nil {
		t.Fatal(err)
	}
	check(3)
}
