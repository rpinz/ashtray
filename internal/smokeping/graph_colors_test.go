package smokeping

import (
	"strings"
	"testing"
)

func TestPresentationGraphColors(t *testing.T) {
	prefix := "*** Presentation ***\n"
	cfg, err := Parse(strings.NewReader(prefix + "colortext = 123456\ncolorborder = abcdef\ncolorbackground = 000000\n" + minimalConfig))
	if err != nil || cfg.GraphTextColor == nil || *cfg.GraphTextColor != [3]byte{0x12, 0x34, 0x56} ||
		cfg.GraphBorderColor == nil || *cfg.GraphBorderColor != [3]byte{0xab, 0xcd, 0xef} ||
		cfg.GraphBackgroundColor == nil || *cfg.GraphBackgroundColor != [3]byte{} {
		t.Fatalf("graph colors: %+v %v", cfg, err)
	}
	for _, invalid := range []string{
		"colortext = 12345", "colorborder = ABCDEF", "colorbackground = #123456",
		"colortext = 123456\ncolortext = 000000",
	} {
		if _, err := Parse(strings.NewReader(prefix + invalid + "\n" + minimalConfig)); err == nil {
			t.Errorf("accepted invalid graph color %q", invalid)
		}
	}
}
