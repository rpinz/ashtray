package web

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/rrd"
)

func TestSmokeDetailGraphStatisticsAgainstPerl(t *testing.T) {
	perl, command := os.Getenv("PERLRRD_PERL"), os.Getenv("REAL_RRDTOOL")
	if perl == "" || command == "" {
		t.Skip("set PERLRRD_PERL and REAL_RRDTOOL for the detail graph oracle")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "detail.rrd")
	const script = `
use strict; use warnings; use JSON::PP; use RRDs;
my ($path, $dir) = @ARGV;
my $start = 1700000000;
RRDs::create($path, "--start", $start-10, "--step", 10,
 "DS:uptime:GAUGE:20:0:U", "DS:loss:GAUGE:20:0:3", "DS:median:GAUGE:20:0:U",
 "DS:ping1:GAUGE:20:0:U", "DS:ping2:GAUGE:20:0:U", "DS:ping3:GAUGE:20:0:U",
 "RRA:AVERAGE:0.5:1:300", "RRA:AVERAGE:0.5:5:300");
my $err = RRDs::error(); die $err if $err;
for my $i (0..100) {
 my $m = $i % 11 ? 0.001 * (1 + $i % 9) : "U";
 my $loss = $i % 13 ? $i % 4 : "U";
 RRDs::update($path, join(":", $start+$i*10, "U", $loss, $m, $m, $m, $m));
 $err = RRDs::error(); die $err if $err;
}
my @results;
for my $end ($start-100, $start+970, $start+973, $start+990, $start+1000, $start+1200) {
 for my $width (20, 73) {
  my ($values) = RRDs::graph("$dir/$end-$width.svg", "--imgformat", "SVG",
   "--start", $end-800, "--end", $end, "--width", $width, "--height", 80,
   "DEF:m=$path:median:AVERAGE", "DEF:l=$path:loss:AVERAGE", "CDEF:p=l,3,/,100,*",
   (map {"PRINT:m:$_:%0.17le"} qw(AVERAGE MIN MAX LAST)),
   (map {"PRINT:p:$_:%0.17le"} qw(AVERAGE MIN MAX LAST)));
  $err = RRDs::error(); die $err if $err;
  push @results, $values;
 }
}
print encode_json(\@results);
`
	output, err := exec.Command(perl, "-I", "../../SmokePing/lib", "-e", script, path, dir).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl detail graph fixture: %v: %s", err, output)
	}
	var oracle [][]string
	if err := json.Unmarshal(output, &oracle); err != nil || len(oracle) != 12 {
		t.Fatalf("invalid Perl detail graph result: %v: %s", err, output)
	}
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: command, BaseDir: dir,
		Filename: path, Step: 10, Pings: 3, Archives: []string{"RRA:AVERAGE:0.5:1:300", "RRA:AVERAGE:0.5:5:300"}})
	if err != nil {
		t.Fatal(err)
	}
	for n, end := range []int64{1699999900, 1700000970, 1700000973, 1700000990, 1700001000, 1700001200} {
		for i, width := range []int{20, 73} {
			series, err := store.GetSmokeDetailForWidth(context.Background(), path, end-800, end, width)
			if err != nil || series.DetailStats == nil {
				t.Fatalf("end %d width %d: %v", end, width, err)
			}
			s := series.DetailStats
			got := []float64{s.MedianAverage / 1000, s.MedianMinimum / 1000, s.MedianMaximum / 1000, s.MedianLast / 1000,
				s.LossAverage, s.LossMinimum, s.LossMaximum, s.LossLast}
			want := oracle[n*2+i]
			if len(want) != len(got) {
				t.Fatalf("invalid Perl results: %v", want)
			}
			for j, text := range want {
				raw := strings.TrimSpace(text)
				var value float64
				var err error
				switch strings.ToLower(raw) {
				case "nan", "+nan", "-nan":
					value = math.NaN()
				default:
					value, err = strconv.ParseFloat(raw, 64)
				}
				if err != nil || (math.IsNaN(value) != math.IsNaN(got[j])) ||
					(!math.IsNaN(value) && math.Abs(got[j]-value) > 1e-10) {
					t.Errorf("end %d width %d statistic %d: Go=%g Perl=%q (%v)", end, width, j, got[j], text, err)
				}
			}
		}
	}
}

func TestSmokeOverviewOlderArchiveAgainstPerl(t *testing.T) {
	perl, command := os.Getenv("PERLRRD_PERL"), os.Getenv("REAL_RRDTOOL")
	if perl == "" || command == "" {
		t.Skip("set PERLRRD_PERL and REAL_RRDTOOL for the archive oracle")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "older.rrd")
	const script = `
	use strict; use warnings; use JSON::PP; use RRDs; use Smokeping;
	my ($path, $dir) = @ARGV;
	my $end = 1700000100;
	RRDs::create($path, "--start", $end-6015, "--step", 15,
	 "DS:uptime:GAUGE:30:0:U", "DS:loss:GAUGE:30:0:3", "DS:median:GAUGE:30:0:U",
	 "DS:ping1:GAUGE:30:0:U", "DS:ping2:GAUGE:30:0:U", "DS:ping3:GAUGE:30:0:U",
	 "RRA:AVERAGE:0.5:1:40", "RRA:AVERAGE:0.5:4:300");
	my $err = RRDs::error(); die $err if $err;
	for my $i (0..400) {
	 my $v = 0.001 * (1 + $i % 7);
	 my @p = ($i % 43 < 6 ? "U" : $v, $i % 11 ? 2*$v : "U", $i % 13 ? 3*$v : "U");
	 RRDs::update($path, join(":", $end-6000+$i*15, "U", $i % 19 ? 0 : "U", $i % 17 ? $v : "U", @p));
	 $err = RRDs::error(); die $err if $err;
	}
	my @results;
	for my $span (1200, 3600) {
	 for my $width (20, 33, 80) {
	  my ($values) = RRDs::graph("$dir/$span-$width.svg", "--start", $end-3-$span, "--end", $end-3,
	   "--width", $width, "--height", 80, "DEF:m=$path:median:AVERAGE",
	   Smokeping::calc_stddev($path,0,3), "VDEF:avsd=sdev0,AVERAGE",
	   "PRINT:m:MAX:%0.12le", "PRINT:m:AVERAGE:%0.12le", "PRINT:avsd:%0.12le");
	  $err = RRDs::error(); die $err if $err;
	  push @results, [map {0+$_} @$values];
	 }
	}
	print encode_json(\@results);
	`
	output, err := exec.Command(perl, "-I", "../../SmokePing/lib", "-e", script, path, dir).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl archive fixture: %v: %s", err, output)
	}
	var oracle [][]float64
	if err := json.Unmarshal(output, &oracle); err != nil || len(oracle) != 6 {
		t.Fatalf("invalid Perl archive result: %v: %s", err, output)
	}
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: command, BaseDir: dir,
		Filename: path, Step: 15, Pings: 3, Archives: []string{"RRA:AVERAGE:0.5:1:40", "RRA:AVERAGE:0.5:4:300"}})
	if err != nil {
		t.Fatal(err)
	}
	for n, span := range []int64{1200, 3600} {
		for i, width := range []int{20, 33, 80} {
			series, err := store.GetSmokeForWidth(context.Background(), path, 1700000097-span, 1700000097, width)
			if err != nil {
				t.Fatalf("span %d width %d: %v", span, width, err)
			}
			detail, err := store.GetSmokeDetailForWidth(context.Background(), path, 1700000097-span, 1700000097, width)
			if err != nil || detail.GraphStats != nil || detail.Step != series.Step || len(detail.Points) != len(series.Points) {
				t.Fatalf("detail span %d width %d: %+v %v", span, width, detail, err)
			}
			if series.Step < 60 {
				t.Fatalf("span %d width %d did not select the older archive: step=%d", span, width, series.Step)
			}
			maximum := 0.0
			unknown := false
			for j, point := range series.Points {
				if got := detail.Points[j].Median; got != point.Median && !(math.IsNaN(got) && math.IsNaN(point.Median)) {
					t.Fatalf("detail span %d width %d interval %d: %g != %g", span, width, j, got, point.Median)
				}
				if !math.IsNaN(point.Median) {
					maximum = math.Max(maximum, point.Median)
				}
				for _, ping := range point.Pings {
					unknown = unknown || math.IsNaN(ping)
				}
			}
			if !unknown {
				t.Fatalf("span %d width %d did not retain any unknown replies", span, width)
			}
			got := []float64{maximum / 1000, series.GraphStats.MedianAverage / 1000, series.GraphStats.ReplyDeviationAverage / 1000}
			want := oracle[n*3+i]
			if len(want) != len(got) {
				t.Fatalf("invalid Perl results: %v", want)
			}
			for j := range got {
				if math.IsNaN(got[j]) || math.IsNaN(want[j]) || math.Abs(got[j]-want[j]) > 1e-10 {
					t.Errorf("span %d width %d statistic %d: Go=%g Perl=%g", span, width, j, got[j], want[j])
				}
			}
		}
	}
}

func TestSmokeOverviewArchiveWidthAgainstPerl(t *testing.T) {
	perl, command := os.Getenv("PERLRRD_PERL"), os.Getenv("REAL_RRDTOOL")
	if perl == "" || command == "" {
		t.Skip("set PERLRRD_PERL and REAL_RRDTOOL for the archive-width oracle")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "width.rrd")
	const script = `
use strict; use warnings; use JSON::PP; use RRDs; use Smokeping;
my ($path, $dir, $command) = @ARGV;
my $start = 1700000000;
RRDs::create($path, "--start", $start-110, "--step", 10,
 "DS:uptime:GAUGE:20:0:U", "DS:loss:GAUGE:20:0:3", "DS:median:GAUGE:20:0:U",
 "DS:ping1:GAUGE:20:0:U", "DS:ping2:GAUGE:20:0:U", "DS:ping3:GAUGE:20:0:U",
 "RRA:AVERAGE:0.5:1:300", "RRA:AVERAGE:0.5:5:300");
my $err = RRDs::error(); die $err if $err;
for my $i (-10..100) {
 my $v = $i % 5 == 0 ? 0.01 : 0;
 RRDs::update($path, join(":", $start+$i*10, "U", 0, $v, $v, $v*2, $v*3));
 $err = RRDs::error(); die $err if $err;
}
my (@max, @fetchmax, @xportmax, @avgdev);
for my $width (20, 33, 50, 80, 600) {
 my ($values) = RRDs::graph("$dir/$width.svg", "--start", $start, "--end", $start+1000,
   "--width", $width, "--height", 80,
   "DEF:m=$path:median:AVERAGE", Smokeping::calc_stddev($path,0,3),
   "VDEF:avsd=sdev0,AVERAGE", "PRINT:m:MAX:%0.12le", "PRINT:avsd:%0.12le");
 $err = RRDs::error(); die $err if $err;
 push @max, 0+$values->[0];
 push @avgdev, 0+$values->[1];
 my ($s, $step, $names, $rows) = RRDs::fetch($path, "AVERAGE", "--start", $start,
   "--end", $start+1000, "--resolution", int(1000/$width));
 $err = RRDs::error(); die $err if $err;
 my $maximum = 0;
 for my $row (@$rows) { $maximum = $row->[2] if defined($row->[2]) && $row->[2] > $maximum }
 push @fetchmax, $maximum;
 open my $pipe, "-|", $command, "xport", "--start", $start, "--end", $start+1000,
   "--maxrows", $width, "DEF:m=$path:median:AVERAGE", "XPORT:m:median" or die $!;
 local $/; my $xml = <$pipe>; close $pipe or die "xport failed";
 my $xmax = 0;
 while ($xml =~ m{<v>([^<]+)</v>}g) {
   my $v = $1; $xmax = $v if $v !~ /nan/i && $v > $xmax;
 }
 push @xportmax, 0+$xmax;
}
my @shifted;
for my $offset (0, 3, 10) {
 for my $endoffset (-50, -30, -23, -20, -13, -10, -3, 0) {
 for my $width (20, 33, 50, 80, 600) {
 my ($values) = RRDs::graph("$dir/shifted-$offset-$endoffset-$width.svg", "--start", $start+$offset, "--end", $start+1000+$endoffset,
   "--width", $width, "--height", 80, "DEF:m=$path:median:AVERAGE",
   Smokeping::calc_stddev($path,0,3), "VDEF:avsd=sdev0,AVERAGE",
   "PRINT:m:MAX:%0.12le", "PRINT:m:AVERAGE:%0.12le", "PRINT:avsd:%0.12le");
 $err = RRDs::error(); die $err if $err;
 push @shifted, [map {0+$_} @$values];
 }
 }
}
my ($default_end) = RRDs::graph("$dir/default-end.svg", "--start", "-1000",
 "DEF:m=$path:median:AVERAGE", "PRINT:m:MAX:%0.12le");
$err = RRDs::error(); die $err if $err;
print encode_json({narrow => $max[0], wide => $max[-1], graph => \@max, fetch => \@fetchmax, xport => \@xportmax, avgdev => \@avgdev, shifted => \@shifted, default_end_unknown => $default_end->[0] =~ /nan/i ? 1 : 0});
`
	output, err := exec.Command(perl, "-I", "../../SmokePing/lib", "-e", script, path, dir, command).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl archive width fixture: %v: %s", err, output)
	}
	var oracle struct {
		Narrow, Wide                float64
		Graph, Fetch, Xport, Avgdev []float64
		Shifted                     [][]float64
		DefaultEndUnknown           int `json:"default_end_unknown"`
	}
	if err := json.Unmarshal(output, &oracle); err != nil {
		t.Fatalf("invalid Perl archive result: %v: %s", err, output)
	}
	if oracle.DefaultEndUnknown != 1 || oracle.Wide == 0 {
		t.Fatal("omitted graph end did not use the current time for an old RRD")
	}
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: command, BaseDir: dir,
		Filename: path, Step: 10, Pings: 3, Archives: []string{"RRA:AVERAGE:0.5:1:300", "RRA:AVERAGE:0.5:5:300"}})
	if err != nil {
		t.Fatal(err)
	}
	history, err := store.GetSmoke(context.Background(), path, 1700000000, 1700001000)
	if err != nil {
		t.Fatal(err)
	}
	maximum := 0.0
	for _, point := range history.Points {
		if !math.IsNaN(point.Median) {
			maximum = math.Max(maximum, point.Median/1000)
		}
	}
	if oracle.Narrow >= oracle.Wide || math.Abs(maximum-oracle.Wide) > 1e-10 || history.Step != 10 {
		t.Fatalf("unexpected graph/fetch archive behavior: Perl=%+v Go max=%g step=%d", oracle, maximum, history.Step)
	}
	expectedGraph := []float64{0.002, 0.01 / 3, 0.005, 0.005, 0.01}
	expectedFetch := []float64{0.002, 0.01, 0.01, 0.01, 0.01}
	if len(oracle.Graph) != len(expectedGraph) || len(oracle.Fetch) != len(expectedFetch) || len(oracle.Xport) != len(expectedGraph) {
		t.Fatalf("unexpected oracle cases: %+v", oracle)
	}
	for i := range expectedGraph {
		if math.Abs(oracle.Graph[i]-expectedGraph[i]) > 1e-10 || math.Abs(oracle.Fetch[i]-expectedFetch[i]) > 1e-10 {
			t.Errorf("width case %d: graph=%g fetch=%g", i, oracle.Graph[i], oracle.Fetch[i])
		}
		if math.Abs(oracle.Xport[i]-oracle.Graph[i]) > 1e-10 {
			t.Errorf("width case %d: graph=%g xport=%g", i, oracle.Graph[i], oracle.Xport[i])
		}
		width := []int{20, 33, 50, 80, 600}[i]
		exported, err := store.GetSmokeForWidth(context.Background(), path, 1700000000, 1700001000, width)
		if err != nil {
			t.Fatalf("width %d: %v", width, err)
		}
		got := 0.0
		var points []SmokeHistoryPoint
		for _, point := range exported.Points {
			if !math.IsNaN(point.Median) {
				got = math.Max(got, point.Median/1000)
			}
			points = append(points, SmokeHistoryPoint{Median: point.Median, Loss: point.Loss, Pings: point.Pings})
		}
		if math.Abs(got-oracle.Graph[i]) > 1e-10 {
			t.Errorf("width %d: Go=%g Perl graph=%g", width, got, oracle.Graph[i])
		}
		if mean := exported.GraphStats.ReplyDeviationAverage / 1000; math.Abs(mean-oracle.Avgdev[i]) > 1e-10 {
			t.Errorf("width %d: Go deviation=%g Perl graph=%g", width, mean, oracle.Avgdev[i])
		}
	}
	offsets := []int64{0, 3, 10}
	endOffsets := []int64{-50, -30, -23, -20, -13, -10, -3, 0}
	if len(oracle.Shifted) != len(offsets)*len(endOffsets)*len(expectedGraph) {
		t.Fatalf("invalid shifted oracle: %+v", oracle.Shifted)
	}
	for k, offset := range offsets {
		for n, endOffset := range endOffsets {
			for i, width := range []int{20, 33, 50, 80, 600} {
				end := int64(1700001000) + endOffset
				shifted, err := store.GetSmokeForWidth(context.Background(), path, 1700000000+offset, end, width)
				if err != nil {
					t.Fatalf("offset %d width %d: %v", offset, width, err)
				}
				results := []float64{shifted.GraphStats.MedianAverage / 1000, shifted.GraphStats.ReplyDeviationAverage / 1000}
				values := oracle.Shifted[(k*len(endOffsets)+n)*len(expectedGraph)+i]
				if len(values) != len(results)+1 {
					t.Fatalf("invalid shifted oracle: %+v", values)
				}
				for j := range results {
					if math.IsNaN(results[j]) || math.IsNaN(values[j+1]) || math.Abs(results[j]-values[j+1]) > 1e-10 {
						t.Errorf("offset %d end offset %d step %d width %d statistic %d: Go=%g Perl=%g", offset, endOffset, shifted.Step, width, j, results[j], values[j+1])
					}
				}
			}
		}
	}
}
