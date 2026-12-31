package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGraphiteProtoWithoutPrefix(t *testing.T) {
	dir := t.TempDir()
	config := `probes:
  - name: latency
    type: fping
    output: [graphite]
    groups:
      - hosts: [example.com]
plugins:
  - name: graphite
    type: graphite
    proto: https
    http_port: 8443
    filename: "{source}-{host}-{field}"
    field: avg
`
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Graphite["graphite"].HTTPURL != "https://127.0.0.1:8443" {
		t.Fatalf("unexpected Graphite URL: %q", cfg.Graphite["graphite"].HTTPURL)
	}
}
