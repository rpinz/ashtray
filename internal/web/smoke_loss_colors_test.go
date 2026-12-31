package web

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokeCustomLossColorsAgainstPerl(t *testing.T) {
	requireSmokePing(t)
	perl := os.Getenv("PERLRRD_PERL")
	if perl == "" {
		var err error
		perl, err = exec.LookPath("perl")
		if err != nil {
			t.Skip("Perl unavailable")
		}
	}
	const script = `
use strict; no warnings; use Smokeping::Colorspace;
for my $color (@ARGV) {
 my @hsl = Smokeping::Colorspace::rgb_to_hsl(Smokeping::Colorspace::web_to_rgb($color));
 $hsl[2] = (1-$hsl[2])*2/3+$hsl[2];
 print Smokeping::Colorspace::rgb_to_web(Smokeping::Colorspace::hsl_to_rgb(@hsl)), "\n";
}
`
	colors := [][3]byte{{0, 0, 0}, {255, 255, 255}, {128, 128, 128}, {255, 0, 0},
		{0, 255, 0}, {0, 0, 255}, {18, 171, 239}, {240, 225, 210}, {1, 2, 3}, {255, 128, 0}}
	for _, red := range []byte{0, 1, 64, 127, 128, 192, 254, 255} {
		for _, green := range []byte{0, 1, 64, 127, 128, 192, 254, 255} {
			for _, blue := range []byte{0, 1, 64, 127, 128, 192, 254, 255} {
				colors = append(colors, [3]byte{red, green, blue})
			}
		}
	}
	args := []string{"-I../../SmokePing/lib", "-e", script}
	for _, color := range colors {
		args = append(args, fmt.Sprintf("%02x%02x%02x", color[0], color[1], color[2]))
	}
	output, err := exec.Command(perl, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl colors: %v: %s", err, output)
	}
	want := strings.Fields(string(output))
	if len(want) != len(colors) {
		t.Fatalf("invalid Perl colors: %q", output)
	}
	for i, color := range colors {
		if got := smokePastelColor(color); got != want[i] {
			t.Errorf("%x: Go=%s Perl=%s", color, got, want[i])
		}
	}
}

func TestSmokeCustomLossThresholds(t *testing.T) {
	palette := smokeCustomLossColors([]smokeping.DetailLossColor{
		{Threshold: 1.5, Color: [3]byte{255, 0, 0}},
		{Threshold: 0, Color: [3]byte{0, 255, 0}},
		{Threshold: 4, Color: [3]byte{0, 0, 255}},
	}, 3)
	for _, tc := range []struct {
		loss       float64
		median     string
		background bool
	}{
		{0, "#00ff00", false},
		{1.0 / 3, "#ff0000", true},
		{0.5, "#ff0000", true},
		{0.6, "", false},
		{1, "", false},
		{math.NaN(), "", false},
	} {
		got := smokeCustomLossColor(palette, tc.loss, 3)
		if got.Median != tc.median || (got.background != "") != tc.background {
			t.Errorf("loss %v: got %+v", tc.loss, got)
		}
	}
	positiveOnly := smokeCustomLossColors([]smokeping.DetailLossColor{
		{Threshold: 1, Color: [3]byte{255, 0, 0}},
	}, 3)
	if got := smokeCustomLossColor(positiveOnly, 0, 3); got.Median != "#ff0000" || got.background == "" {
		t.Fatalf("zero loss below first positive threshold: %+v", got)
	}
}

func TestNativeDetailCustomLossColors(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeLossBackground(true)
	d.ConfigureSmokeLossColors([]smokeping.DetailLossColor{
		{Threshold: 1.5, Color: [3]byte{255, 0, 0}, Label: "Some <loss>"},
		{Threshold: 0, Color: [3]byte{0, 255, 0}, Label: "No loss"},
		{Threshold: 4, Color: [3]byte{0, 0, 255}, Label: "Ignored"},
	})
	nan := math.NaN()
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 1, Until: 6, Step: 1, Points: []SmokeHistoryPoint{
			{Loss: 0, Median: 1, Pings: []float64{1, 1, 1}},
			{Loss: 1.0 / 3, Median: 2, Pings: []float64{nan, 2, 2}},
			{Loss: 0.5, Median: 3, Pings: []float64{nan, 3, 3}},
			{Loss: 1, Median: 4, Pings: []float64{nan, nan, nan}},
			{Loss: nan, Median: 5, Pings: []float64{5, 5, 5}},
		}}, nil
	})
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK || strings.Count(body, `class="smoke-median"`) != 3 ||
		strings.Count(body, `class="history-median-line"`) != 1 ||
		strings.Count(body, `class="history-median-base"`) != 1 ||
		strings.Count(body, `class="history-median-base-point"`) != 5 ||
		strings.Count(body, `class="history-loss-background"`) != 2 ||
		strings.Contains(body, `data-default-shade=`) ||
		!strings.Contains(body, `data-graph-loss="0"`) || !strings.Contains(body, `data-graph-loss="3"`) ||
		!strings.Contains(body, `style="fill: #00ff00"`) || !strings.Contains(body, `style="fill: #ff0000"`) ||
		!strings.Contains(body, "Some &lt;loss&gt;") || strings.Contains(body, "Ignored") {
		t.Fatalf("custom loss colors: %d %s", response.Code, body)
	}
	d.ConfigureSmokeLossBackground(false)
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h", nil))
	if strings.Contains(response.Body.String(), "history-loss-background") ||
		!strings.Contains(response.Body.String(), `style="fill: #ff0000"`) {
		t.Fatalf("disabled background changed median colors: %s", response.Body)
	}
}
