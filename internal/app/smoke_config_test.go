package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSmokeMedianConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, kind, value string
		want              bool
		invalid           bool
	}{
		{"enabled", "fping", "true", true, false},
		{"disabled", "fping", "false", false, false},
		{"mtr", "fping_mtr", "true", true, false},
		{"invalid", "fping", `"true"`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			config := "probes:\n  - name: probe\n    type: " + tc.kind + "\n    host: example.com\n    groups: [{name: hosts, hosts: [example.com]}]\n    smoke_median: " + tc.value + "\n    output: [vodka]\nplugins:\n  - {name: vodka, type: vodka}\n"
			if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(dir)
			if tc.invalid {
				if err == nil || !strings.Contains(err.Error(), "smoke_median must be a boolean") {
					t.Fatalf("expected validation error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := false
			if tc.kind == "fping" {
				got = cfg.Probes[0].SmokeMedian
			} else {
				got = cfg.MTRProbes[0].SmokeMedian
			}
			if got != tc.want {
				t.Fatalf("SmokeMedian = %v, want %v", got, tc.want)
			}
		})
	}
}
