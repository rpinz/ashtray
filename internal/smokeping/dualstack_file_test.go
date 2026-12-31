package smokeping

import (
	"strings"
	"testing"
)

func TestNativeDualStackFileSetting(t *testing.T) {
	input := strings.Replace(minimalConfig, "*** General ***", "*** General ***\ndualstack_file = comparisons/pairs.json", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil || cfg.DualStackFile != "comparisons/pairs.json" {
		t.Fatalf("native dual-stack setting: %q %v", cfg.DualStackFile, err)
	}
	cfg, err = Parse(strings.NewReader(minimalConfig))
	if err != nil || cfg.DualStackFile != "" {
		t.Fatalf("omitted setting did not opt out: %q %v", cfg.DualStackFile, err)
	}
	for _, path := range []string{
		"", "/pairs.json", "../pairs.json", "sub/../pairs.json", "./pairs.json",
		"sub//pairs.json", "sub/", `sub\pairs.json`, "sub/%2e%2e/pairs.json",
		"pairs json", strings.Repeat("x", 4097), strings.Repeat("sub/", 32) + "pairs.json",
	} {
		t.Run(path[:min(len(path), 40)], func(t *testing.T) {
			input := strings.Replace(minimalConfig, "*** General ***", "*** General ***\ndualstack_file = "+path, 1)
			if _, err := Parse(strings.NewReader(input)); err == nil {
				t.Fatalf("unsafe or excessive comparison file path accepted: %q", path)
			}
		})
	}
	duplicate := strings.Replace(input, "dualstack_file = comparisons/pairs.json", "dualstack_file = pairs.json\ndualstack_file = other.json", 1)
	if _, err := Parse(strings.NewReader(duplicate)); err == nil {
		t.Fatal("duplicate setting accepted")
	}
}
