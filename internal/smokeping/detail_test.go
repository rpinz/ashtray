package smokeping

import (
	"strings"
	"testing"
	"time"
)

func TestDetailRangeUnits(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"1s", time.Second}, {"2m", 2 * time.Minute}, {"3h", 3 * time.Hour},
		{"4d", 4 * 24 * time.Hour}, {"1w", 7 * 24 * time.Hour}, {"1y", 365 * 24 * time.Hour},
	} {
		got, err := ParseDetailRange(tc.value)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %v, %v; want %v", tc.value, got, err, tc.want)
		}
	}
}

func TestPresentationDetailConfig(t *testing.T) {
	presentation := `*** Presentation ***
literalsearch = yes
+ detail
width = 600
height = 200
unison_tolerance = 2.5
max_rtt = 0.8
strftime = %F %H:%M
nodata_color = f0e1d2
loss_background = yes
logarithmic = yes
"Last 3 Hours" 3h
"Last 400 Days" 400d
Week 1w
`
	cfg, err := Parse(strings.NewReader(presentation + minimalConfig))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.LiteralSearch || cfg.DetailWidth != 600 || cfg.DetailHeight != 200 || cfg.UnisonTolerance != 2.5 || cfg.DetailMaxRTT != 0.8 || cfg.DetailTimeFormat != "%F %H:%M" ||
		cfg.DetailNoDataColor == nil || *cfg.DetailNoDataColor != [3]byte{0xf0, 0xe1, 0xd2} || !cfg.DetailLossBackground || !cfg.DetailLogarithmic ||
		len(cfg.DetailRanges) != 3 || cfg.DetailRanges[0] != (DetailRange{Label: "Last 3 Hours", Range: "3h"}) ||
		cfg.DetailRanges[1] != (DetailRange{Label: "Last 400 Days", Range: "400d"}) {
		t.Fatalf("unexpected presentation: %#v", cfg)
	}
	linear, err := Parse(strings.NewReader(strings.Replace(presentation, "logarithmic = yes", "logarithmic = no", 1) + minimalConfig))
	if err != nil || linear.DetailLogarithmic {
		t.Fatalf("explicit linear scale: %#v, %v", linear, err)
	}
	for _, invalid := range []string{
		"+ detail\nheight = 100\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\n",
		"+ detail\nwidth = 0\nheight = 100\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\n\"zero\" 0h\n",
		"+ detail\nwidth = 600\nheight = 100\n\"huge\" 11y\n",
		"+ detail\nwidth = 600\nheight = 100\n\"overflow\" 999999999999999999999999y\n",
		"+ detail\nwidth = 600\nheight = 100\nlogarithmic = maybe\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nlogarithmic = no\nlogarithmic = no\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nmax_rtt = -1\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nmax_rtt = NaN\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nmax_rtt = 1e309\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nmax_rtt = 1\nmax_rtt = 2\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nstrftime = %n\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nnodata_color = F0E1D2\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nloss_background = maybe\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nloss_background = yes\nloss_background = no\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nnodata_color = f0e1d2\nnodata_color = 123456\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nunison_tolerance = 1\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nunison_tolerance = NaN\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nunison_tolerance = 1e309\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nunison_tolerance = 2\nunison_tolerance = 3\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\nwidth = 300\n\"3 hours\" 3h\n",
		"+ detail\nwidth = 600\nheight = 100\n\"3 hours\" 3h\n+ detail\n",
	} {
		if _, err := Parse(strings.NewReader("*** Presentation ***\n" + invalid + minimalConfig)); err == nil {
			t.Errorf("accepted invalid detail config %q", invalid)
		}
	}
}

func TestPresentationOverviewConfig(t *testing.T) {
	cfg, err := Parse(strings.NewReader("*** Presentation ***\n+ overview\nwidth = 600\nheight = 50\nrange = 10h\nmax_rtt = 0.8\nmedian_color = 12abef\nstrftime = %F %H:%M\n" + minimalConfig))
	if err != nil || cfg.OverviewWidth != 600 || cfg.OverviewHeight != 50 || cfg.OverviewRange != "10h" ||
		cfg.OverviewMaxRTT != 0.8 || cfg.OverviewMedianColor == nil || *cfg.OverviewMedianColor != [3]byte{0x12, 0xab, 0xef} || cfg.OverviewTimeFormat != "%F %H:%M" {
		t.Fatalf("unexpected overview: %#v, %v", cfg, err)
	}

	for _, invalid := range []string{
		"+ overview\nwidth = 600\n",
		"+ overview\nwidth = 9\nheight = 50\n",
		"+ overview\nwidth = 600\nheight = 4097\n",
		"+ overview\nwidth = 600\nheight = 50\nrange = 0h\n",
		"+ overview\nwidth = 600\nheight = 50\nrange = 11y\n",
		"+ overview\nwidth = 600\nheight = 50\nrange = 10h\nrange = 1h\n",
		"+ overview\nwidth = 600\nheight = 50\nmax_rtt = -1\n",
		"+ overview\nwidth = 600\nheight = 50\nmax_rtt = NaN\n",
		"+ overview\nwidth = 600\nheight = 50\nmax_rtt = 1e309\n",
		"+ overview\nwidth = 600\nheight = 50\nmax_rtt = 1\nmax_rtt = 2\n",
		"+ overview\nwidth = 600\nheight = 50\nmedian_color = 12ABEF\n",
		"+ overview\nwidth = 600\nheight = 50\nmedian_color = #123456\n",
		"+ overview\nwidth = 600\nheight = 50\nmedian_color = 12345g\n",
		"+ overview\nwidth = 600\nheight = 50\nmedian_color = 123\n",
		"+ overview\nwidth = 600\nheight = 50\nmedian_color = 123456\nmedian_color = ffffff\n",
		"+ overview\nwidth = 600\nheight = 50\nstrftime = %n\n",
		"+ overview\nwidth = 600\nheight = 50\n+ overview\n",
	} {
		if _, err := Parse(strings.NewReader("*** Presentation ***\n" + invalid + minimalConfig)); err == nil {
			t.Errorf("accepted invalid overview config %q", invalid)
		}
	}
}

func TestPresentationLegacySettings(t *testing.T) {
	cfg, err := Parse(strings.NewReader("*** Presentation ***\ntemplate = /not/read.html\ncharset = UTF-8\nhtmltitle = no\ngraphborders = no\n" + minimalConfig))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.GraphNoBorders {
		t.Fatal("expected borderless graphs")
	}
	for _, warning := range []string{"Presentation.template", "Presentation.htmltitle = no"} {
		if !strings.Contains(strings.Join(cfg.Warnings, "|"), warning) {
			t.Errorf("missing compatibility warning %q: %v", warning, cfg.Warnings)
		}
	}
	for _, line := range []string{"charset = latin1", "htmltitle = maybe", "graphborders = maybe", "unknown = yes"} {
		if _, err := Parse(strings.NewReader("*** Presentation ***\n" + line + "\n" + minimalConfig)); err == nil {
			t.Errorf("accepted %q", line)
		}
	}
}
