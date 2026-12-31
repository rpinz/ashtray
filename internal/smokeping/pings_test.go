package smokeping

import (
	"strings"
	"testing"
)

func TestTargetPingsInheritance(t *testing.T) {
	input := strings.Replace(minimalConfig, "+ FPing\nbinary = /usr/bin/fping", "+ DNS\nbinary = /usr/bin/dig", 1)
	input = strings.Replace(input, "probe = FPing", "probe = DNS\npings = 6", 1)
	input = strings.Replace(input, "++ router\nhost = router.example.net\nmenu", "++ router\nhost = router.example.net\npings = 4\nmenu", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Targets[0].Pings != 4 || cfg.Targets[1].Pings != 6 || cfg.Targets[2].Pings != 6 {
		t.Fatalf("unexpected inherited ping counts: %+v", cfg.Targets)
	}
	for _, invalid := range []string{
		strings.Replace(input, "pings = 6", "pings = 2", 1),
		strings.Replace(input, "pings = 6", "pings = 1001", 1),
		strings.Replace(input, "pings = 6", "pings = -3", 1),
		strings.Replace(minimalConfig, "probe = FPing", "probe = FPing\npings = 3", 1),
	} {
		if _, err := Parse(strings.NewReader(invalid)); err == nil {
			t.Errorf("accepted invalid ping count configuration: %s", invalid)
		}
	}
}
