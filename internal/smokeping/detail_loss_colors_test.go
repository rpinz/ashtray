package smokeping

import (
	"strings"
	"testing"
)

func TestPresentationDetailLossColors(t *testing.T) {
	presentation := "*** Presentation ***\n+ detail\nwidth = 600\nheight = 100\nHour 1h\n++ loss_colors\n" +
		"0 12abef \"No loss\"\n1.5 ff0000 \"Some loss\"\n10 000000 High\n"
	cfg, err := Parse(strings.NewReader(presentation + minimalConfig))
	if err != nil || len(cfg.DetailLossColors) != 3 ||
		cfg.DetailLossColors[1] != (DetailLossColor{Threshold: 1.5, Color: [3]byte{255, 0, 0}, Label: "Some loss"}) {
		t.Fatalf("unexpected loss colors: %#v %v", cfg.DetailLossColors, err)
	}
	for _, row := range []string{
		"1 FF0000 bad", "1 123 bad", "-1 ff0000 bad", "NaN ff0000 bad", "1 ff0000",
		"1 ff0000 one\n1.0 000000 duplicate", "1000000001 ff0000 bad", "1 ff0000 " + strings.Repeat("x", 121),
	} {
		input := "*** Presentation ***\n+ detail\nwidth = 600\nheight = 100\nHour 1h\n++ loss_colors\n" + row + "\n"
		if _, err := Parse(strings.NewReader(input + minimalConfig)); err == nil {
			t.Errorf("accepted invalid loss color %q", row)
		}
	}
	empty := "*** Presentation ***\n+ detail\nwidth = 600\nheight = 100\nHour 1h\n++ loss_colors\n"
	if _, err := Parse(strings.NewReader(empty + minimalConfig)); err == nil {
		t.Fatal("accepted empty loss colors")
	}
}
