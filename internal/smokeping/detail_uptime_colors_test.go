package smokeping

import (
	"strings"
	"testing"
)

func TestPresentationDetailUptimeColors(t *testing.T) {
	prefix := "*** Presentation ***\n+ detail\nwidth = 600\nheight = 100\nHour 1h\n++ uptime_colors\n"
	cfg, err := Parse(strings.NewReader(prefix + "3600 00ff00 \"Under an hour\"\n1000000000000 ffff00 Long\n" + minimalConfig))
	if err != nil || len(cfg.DetailUptimeColors) != 2 ||
		cfg.DetailUptimeColors[0] != (DetailUptimeColor{Threshold: 3600, Color: [3]byte{0, 255, 0}, Label: "Under an hour"}) {
		t.Fatalf("unexpected uptime colors: %#v %v", cfg.DetailUptimeColors, err)
	}
	for _, rows := range []string{
		"", "1 FF0000 bad", "1 123 bad", "-1 ff0000 bad", "NaN ff0000 bad", "1 ff0000",
		"1 ff0000 one\n1.0 000000 duplicate", "1000000000001 ff0000 bad",
		"1 ff0000 " + strings.Repeat("x", 121), "1 ff0000 one\n++ uptime_colors\n2 000000 two",
	} {
		if _, err := Parse(strings.NewReader(prefix + rows + "\n" + minimalConfig)); err == nil {
			t.Errorf("accepted invalid uptime colors %q", rows)
		}
	}
}
