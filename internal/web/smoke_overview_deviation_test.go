package web

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/rpinz/ashtray/internal/rrd"
)

func TestOverviewReplyDeviationAgainstPerl(t *testing.T) {
	perl, command := os.Getenv("PERLRRD_PERL"), os.Getenv("REAL_RRDTOOL")
	if perl == "" || command == "" {
		t.Skip("set PERLRRD_PERL and REAL_RRDTOOL for the overview deviation oracle")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "deviation.rrd")
	const script = `
use strict; use warnings; use JSON::PP; use RRDs; use Smokeping;
my ($path, $image) = @ARGV;
my $start = 1700000040;
RRDs::create($path, "--start", $start-10, "--step", 10,
 "DS:uptime:GAUGE:20:0:U", "DS:loss:GAUGE:20:0:3", "DS:median:GAUGE:20:0:U",
 "DS:ping1:GAUGE:20:0:U", "DS:ping2:GAUGE:20:0:U", "DS:ping3:GAUGE:20:0:U",
 "RRA:AVERAGE:0.5:1:100");
my $err = RRDs::error(); die $err if $err;
my @samples = ([0,0.003,0.001,0.003,0.005], [1,0.004,"U",0.004,0.008],
 [3,"U","U","U","U"], [0,0,0,0,0], [0,0.006,0.002,0.006,0.010], [3,"U","U","U","U"]);
for my $i (0..$#samples) {
 RRDs::update($path, join(":", $start+$i*10, "U", @{$samples[$i]}));
 $err = RRDs::error(); die $err if $err;
}
my ($printed) = RRDs::graph($image, "--start", $start, "--end", $start+50,
 "--width", 600, "--height", 80, Smokeping::calc_stddev($path,0,3),
 "VDEF:avsd=sdev0,AVERAGE", "PRINT:avsd:%0.12le");
$err = RRDs::error(); die $err if $err;
print encode_json({average => 0+$printed->[0]});
`
	output, err := exec.Command(perl, "-I", "../../SmokePing/lib", "-e", script, path, filepath.Join(dir, "oracle.svg")).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl overview deviation: %v: %s", err, output)
	}
	var oracle struct {
		Average float64 `json:"average"`
	}
	if err := json.Unmarshal(output, &oracle); err != nil {
		t.Fatalf("invalid Perl deviation: %v: %s", err, output)
	}
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: command, BaseDir: dir,
		Filename: path, Step: 10, Pings: 3, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	history, err := store.GetSmoke(context.Background(), path, 1700000040, 1700000090)
	if err != nil {
		t.Fatal(err)
	}
	var sum float64
	for _, point := range history.Points {
		sum += overviewReplyDeviation(point.Pings)
	}
	average := sum / float64(len(history.Points)) / 1000
	if math.IsNaN(average) || math.Abs(average-oracle.Average) > 1e-10 {
		t.Fatalf("Go average deviation %g seconds, Perl %g; points=%+v", average, oracle.Average, history.Points)
	}
}
