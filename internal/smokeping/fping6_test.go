package smokeping

import (
	"strings"
	"testing"
)

func TestFPing6Config(t *testing.T) {
	input := strings.ReplaceAll(minimalConfig, "FPing", "FPing6")
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Probes["FPing6"] == nil || cfg.Probes["FPing6"].Protocol != "6" || cfg.Targets[0].Probe != "FPing6" {
		t.Fatalf("unexpected FPing6 config: %#v", cfg)
	}
	input = strings.Replace(input, "binary = /usr/bin/fping", "binary = /usr/bin/fping\nprotocol = 4", 1)
	cfg, err = Parse(strings.NewReader(input))
	if err != nil || cfg.Probes["FPing6"].Protocol != "4" {
		t.Fatalf("FPing6 protocol override: %#v: %v", cfg, err)
	}
	input = strings.Replace(input, "probe = FPing6", "probe = FPing", 1)
	if _, err := Parse(strings.NewReader(input)); err == nil {
		t.Fatal("accepted target with unmatched probe")
	}
}
