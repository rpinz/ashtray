package rrd

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func TestSmokeRRDPerlInteroperability(t *testing.T) {
	perl, command := os.Getenv("PERLRRD_PERL"), os.Getenv("REAL_RRDTOOL")
	if perl == "" || command == "" {
		t.Skip("set PERLRRD_PERL and REAL_RRDTOOL to test Perl RRD interoperability")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "perl.rrd")
	ts := time.Now().Unix()/10*10 - 30
	create := `use strict; use warnings; use RRDs;
RRDs::create($ARGV[0], "--start", $ARGV[1], "--step", 10,
 "DS:uptime:GAUGE:20:0:U", "DS:loss:GAUGE:20:0:3",
 "DS:median:GAUGE:20:0:U", "DS:ping1:GAUGE:20:0:U",
 "DS:ping2:GAUGE:20:0:U", "DS:ping3:GAUGE:20:0:U",
 "RRA:AVERAGE:0.5:1:100");
my $err = RRDs::error(); die $err if $err;
`
	if data, err := exec.Command(perl, "-e", create, path, strconv.FormatInt(ts-20, 10)).CombinedOutput(); err != nil {
		t.Fatalf("Perl create: %v: %s", err, data)
	}
	output, err := NewSmoke(context.Background(), SmokeConfig{BaseDir: dir, Command: command, Filename: "{host}.rrd", Step: 10, Pings: 3, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	row := map[string]any{"host": "perl", "cnt": 3, "loss": 1.0 / 3, "data": []float64{1, 5}}
	if err := output.Emit(message.Message{Type: "fping", Source: "ping", TS: float64(ts), Data: []map[string]any{row}}); err != nil {
		t.Fatal(err)
	}
	read := `use strict; use warnings; use RRDs;
my $info = RRDs::info($ARGV[0]); my $err = RRDs::error(); die $err if $err;
print join(" ", map { $info->{"ds[$_].last_ds"} } qw(uptime loss median ping1 ping2 ping3));
`
	data, err := exec.Command(perl, "-e", read, path).CombinedOutput()
	if err != nil || string(data) != "U 1 0.005 0.001 0.005 U" {
		t.Fatalf("Perl read Go update: %v: %s", err, data)
	}
	row = map[string]any{"host": "go", "cnt": 3, "loss": 0.0, "data": []float64{5, 5, 5}}
	if err := output.Emit(message.Message{Type: "fping", Source: "ping", TS: float64(ts), Data: []map[string]any{row}}); err != nil {
		t.Fatal(err)
	}
	goPath := filepath.Join(dir, "go.rrd")
	compare := `use strict; use warnings; use Smokeping::RRDtools;
my $want = ["--step", "10",
 "DS:uptime:GAUGE:20:0:U", "DS:loss:GAUGE:20:0:3",
 "DS:median:GAUGE:20:0:U", "DS:ping1:GAUGE:20:0:U",
 "DS:ping2:GAUGE:20:0:U", "DS:ping3:GAUGE:20:0:U",
 "RRA:AVERAGE:0.5:1:100"];
my ($fatal, $message) = Smokeping::RRDtools::compare($ARGV[0], $want);
die $message if $fatal;
`
	data, err = exec.Command(perl, "-I", "../../SmokePing/lib", "-e", compare, goPath).CombinedOutput()
	if err != nil {
		t.Fatalf("SmokePing schema comparison: %v: %s", err, data)
	}
	update := `use strict; use warnings; use RRDs;
RRDs::update($ARGV[0], $ARGV[1] . ":U:0:0.005:0.005:0.005:0.005");
my $err = RRDs::error(); die $err if $err;
`
	data, err = exec.Command(perl, "-e", update, goPath, strconv.FormatInt(ts+10, 10)).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl update Go RRD: %v: %s", err, data)
	}
	data, err = exec.Command(perl, "-e", update, goPath, strconv.FormatInt(ts+20, 10)).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl update Go RRD: %v: %s", err, data)
	}
	series, err := output.Get(context.Background(), goPath, "median", ts-10, ts+30)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, value := range series.Values {
		found = found || math.Abs(value-5) < 1e-8
	}
	if !found {
		t.Fatalf("Go could not read Perl update: %#v", series)
	}
	if _, err := output.Get(context.Background(), goPath, "ping1", ts-10, ts+20); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("unsupported history field accepted: %v", err)
	}
}
