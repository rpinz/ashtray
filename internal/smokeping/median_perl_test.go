package smokeping

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMedianMatcherAgainstSmokePing(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl is unavailable")
	}
	cases := [][]any{
		{},
		{"S", .1},
		{nil, .1, .2, .3},
		{.1, .2, .3, .4},
		{.1, .2, .1, .2},
		{.01, .02, nil, nil},
		{.01, .02, .04},
		{.1, .1, .15, .15},
		{.1, .1, .15000000001, .15000000001},
		{.1, .1, .1500000001, .1500000001},
	}
	input, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	const script = `
use strict;
use warnings;
use JSON::PP;
unshift @INC, shift @ARGV;
require Smokeping::matchers::Median;
my $cases = decode_json(do { local $/; <STDIN> });
my $matcher = Smokeping::matchers::Median->new(old => 2, new => 2, diff => 0.05);
my @results;
for my $values (@$cases) {
    push @results, $matcher->Test({rtt => $values}) ? JSON::PP::true : JSON::PP::false;
}
print encode_json(\@results);
`
	cmd := exec.Command(perl, "-e", script, filepath.Join("..", "..", "SmokePing", "lib"))
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var expected []bool
	if err := json.Unmarshal(output, &expected); err != nil || len(expected) != len(cases) {
		t.Fatalf("SmokePing median oracle result %q: %v", output, err)
	}
	matcher, err := CompileMatcher("Median(old=>2,new=>2,diff=>0.05)")
	if err != nil {
		t.Fatal(err)
	}
	for i, fixture := range cases {
		var values []AlertValue
		for _, raw := range fixture {
			switch value := raw.(type) {
			case nil:
				values = append(values, AlertValue{Unknown: true})
			case string:
				values = append(values, AlertValue{Startup: true})
			case float64:
				values = append(values, AlertValue{Value: value * 1000})
			}
		}
		if got := matcher.Match(nil, values, false); got != expected[i] {
			t.Errorf("%#v: Go=%v Perl=%v", fixture, got, expected[i])
		}
	}
}
