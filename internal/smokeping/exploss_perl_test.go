package smokeping

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestExpLossAgainstSmokePing(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl is unavailable")
	}
	cases := [][]any{
		{}, {"S"}, {"S", 0}, {"S", 20, 20},
		{"S", 100, 100}, {0, 100, 100}, {100, 0, 0},
		{10, 30, 20, 40}, {100, nil, 100}, {"S", "S", "S"},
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
require Smokeping::matchers::ExpLoss;
my $cases = decode_json(do { local $/; <STDIN> });
my @results;
for my $fast (0, 2) {
    my $matcher = Smokeping::matchers::ExpLoss->new(hist=>4, rising=>40, falling=>20, skip=>1, fast=>$fast);
    for my $previous (0, 1) {
        for my $values (@$cases) {
            push @results, $matcher->Test({loss=>$values, prevmatch=>$previous}) ? JSON::PP::true : JSON::PP::false;
        }
    }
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
	if err := json.Unmarshal(output, &expected); err != nil || len(expected) != len(cases)*4 {
		t.Fatalf("SmokePing ExpLoss oracle result %q: %v", output, err)
	}
	index := 0
	for _, fast := range []string{"0", "2"} {
		matcher, err := CompileMatcher("ExpLoss(hist=>4,rising=>40,falling=>20,skip=>1,fast=>" + fast + ")")
		if err != nil {
			t.Fatal(err)
		}
		for _, previous := range []bool{false, true} {
			for _, fixture := range cases {
				var values []AlertValue
				for _, raw := range fixture {
					switch value := raw.(type) {
					case nil:
						values = append(values, AlertValue{Unknown: true})
					case string:
						values = append(values, AlertValue{Startup: true})
					case int:
						values = append(values, AlertValue{Value: float64(value)})
					}
				}
				if got := matcher.Match(values, nil, previous); got != expected[index] {
					t.Errorf("fast=%s previous=%v %#v: Go=%v Perl=%v", fast, previous, fixture, got, expected[index])
				}
				index++
			}
		}
	}
}
