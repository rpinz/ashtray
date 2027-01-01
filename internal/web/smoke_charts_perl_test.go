package web

import (
	"encoding/json"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func TestSmokeChartSortersMatchBundledPerl(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	script := `for my $i ({pings=>[1,2,3],median=>2,loss=>0},{pings=>[0],median=>0,loss=>0},{pings=>[],median=>undef,loss=>3}) {
for my $s (qw(StdDev Max Loss Median)) { my $c="Smokeping::sorters::$s"; print $c->new(entries=>3)->CalcValue($i), " "; }}`
	output, err := exec.Command(perl, "-I../../SmokePing/lib",
		"-MSmokeping::sorters::StdDev", "-MSmokeping::sorters::Max",
		"-MSmokeping::sorters::Loss", "-MSmokeping::sorters::Median", "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("bundled sorters: %v: %s", err, output)
	}
	values := strings.Fields(string(output))
	if len(values) != 12 {
		t.Fatalf("unexpected sorter output: %s", output)
	}
	rows := []smokeChartSample{
		{Raw: json.RawMessage(`{"cnt":3,"data":[1000,2000,3000],"median":2000}`), Loss: 0},
		{Raw: json.RawMessage(`{"cnt":1,"data":[0],"median":0}`), Loss: 0},
		{Raw: json.RawMessage(`{"cnt":3,"data":[]}`), Loss: 1},
	}
	for i, row := range rows {
		for j, sorter := range []string{"StdDev", "Max", "Loss", "Median"} {
			want, err := strconv.ParseFloat(values[4*i+j], 64)
			if err != nil {
				t.Fatal(err)
			}
			_, rank, ok := smokeChartValue(sorter, row)
			if !ok {
				rank = -1
			}
			if math.Abs(rank-want) > 1e-12 {
				t.Errorf("%s fixture %d: rank %g, Perl %g", sorter, i, rank, want)
			}
		}
	}
}
