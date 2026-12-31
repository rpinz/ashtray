package web

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func TestSmokeLossBackgroundAgainstPerl(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	const script = `
use strict; use warnings;
use Smokeping::Colorspace;
my ($p, $loss) = @ARGV;
sub max { $_[0] > $_[1] ? $_[0] : $_[1] }
my %colors = (
  0 => '26ff00', max(int(.01*$p), 1) => '00b8ff',
  max(int(.05*$p), 2) => '0059ff', max(int(.10*$p), 3) => '7e00ff',
  max(int(.25*$p), 4) => 'ff00ff', max(int(.50*$p), 5) => 'ff5500',
  $p-1 => 'ff0000', $p => 'a00000'
);
my $last = -1;
for my $threshold (sort {$a <=> $b} keys %colors) {
  next if $threshold > $p;
  if ($loss > $last && $loss <= $threshold) {
    last if $threshold == 0;
    my @hsl = Smokeping::Colorspace::rgb_to_hsl(Smokeping::Colorspace::web_to_rgb($colors{$threshold}));
    $hsl[2] = (1-$hsl[2])*2/3+$hsl[2];
    print Smokeping::Colorspace::rgb_to_web(Smokeping::Colorspace::hsl_to_rgb(@hsl));
    last;
  }
  $last = $threshold;
}
`
	for _, pings := range []int{1, 3, 5, 20, 100} {
		for _, count := range []float64{0, 0.5, 1, 1.5, 2, 3, float64(pings) / 2, float64(pings - 1), float64(pings)} {
			if count > float64(pings) || count < 0 {
				continue
			}
			output, err := exec.Command(perl, "-I../../SmokePing/lib", "-e", script,
				strconv.Itoa(pings), strconv.FormatFloat(count, 'f', -1, 64)).CombinedOutput()
			got := newLossBackgroundScale(pings).color(count / float64(pings))
			if err != nil || got != string(output) {
				t.Errorf("pings=%d loss=%g: Go=%q Perl=%q err=%v", pings, count, got, output, err)
			}
		}
	}
	if got := newLossBackgroundScale(3).color(math.NaN()); got != "" {
		t.Fatalf("unknown loss got a loss color: %q", got)
	}
}

func TestNativeDetailLossBackground(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureSmokeHistoryHosts(map[string]string{"p": "h"})
	d.ConfigureSmokeLossBackground(true)
	d.ConfigureSmokeNoDataColor(&[3]byte{0xf0, 0xe1, 0xd2})
	nan := math.NaN()
	d.ConfigureSmokeHistory(map[string]bool{"p": true}, func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error) {
		return SmokeHistorySeries{From: 1, Until: 5, Step: 1, Points: []SmokeHistoryPoint{
			{Loss: 0, Median: 1, Pings: []float64{1, 1, 1}},
			{Loss: 1.0 / 3, Median: 1, Pings: []float64{nan, 1, 1}},
			{Loss: 1, Median: nan, Pings: []float64{nan, nan, nan}},
			{Loss: nan, Median: nan, Pings: []float64{nan, nan, nan}},
		}}, nil
	})
	response := httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK || strings.Count(body, `class="history-loss-background"`) != 2 ||
		!strings.Contains(body, `style="fill: #a9e7ff"`) || !strings.Contains(body, `style="fill: #ff8a8a"`) ||
		!strings.Contains(body, `data-default-shade="#a9e7ff"`) || !strings.Contains(body, `data-default-shade="#ff8a8a"`) ||
		strings.Count(body, `class="history-nodata"`) != 1 {
		t.Fatalf("loss/unknown background mismatch: %d %s", response.Code, body)
	}
	d.ConfigureSmokeLossBackground(false)
	response = httptest.NewRecorder()
	d.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?source=p&host=h", nil))
	if strings.Contains(response.Body.String(), "history-loss-background") {
		t.Fatal("disabled loss background remained visible")
	}
}
