package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProbeOutputRoutingUsesProbeDeclaration(t *testing.T) {
	dir := t.TempDir()
	input := "plugins:\n- name: unused\n  type: graphite\n  host: 127.0.0.1\nprobes:\n- name: latency\n  type: fping\n  output: []\n  groups:\n  - name: local\n    hosts: [localhost]\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}

	if len(cfg.Probes) != 1 || cfg.Probes[0].Name != "latency" || len(cfg.Probes[0].Hosts) != 1 {
		t.Fatalf("probe was not configured: %#v", cfg.Probes)
	}
	if len(cfg.ProbeOutputs["latency"]) != 0 {
		t.Fatalf("plugin-template output was routed despite no probe output declaration: %#v", cfg.ProbeOutputs["latency"])
	}
}

func TestUnusedBuiltinOutputsAreNotInitialized(t *testing.T) {
	for _, kind := range []string{"graphite", "prometheus", "zeromq", "whisper", "rrd", "smokeping_rrd", "vodka"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			input := "plugins:\n- name: unused\n  type: " + kind + "\nprobes:\n- name: latency\n  type: fping\n  output: []\n  groups:\n  - name: local\n    hosts: [localhost]\n"
			if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(dir)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.DashboardOutput != "" || len(cfg.Graphite)+len(cfg.Prometheus)+len(cfg.ZeroMQ)+len(cfg.Whisper)+len(cfg.RRD)+len(cfg.SmokeRRD)+len(cfg.CustomOutputs) != 0 {
				t.Fatalf("unused output was initialized/validated: %+v", cfg)
			}
		})
	}
}
