package smokeping

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRatioMatchersAgainstSmokePing(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl is unavailable")
	}
	cases := [][]any{
		{},
		{.1, .2, .3},
		{"S", .1, .2, .3},
		{.1, nil, .3, .4},
		{.1, .2, .3, .4},
		{.1, .2, .1, .2},
		{.01, .02, nil, nil},
		{.01, "S", .04, .05},
		{nil, .01, .04, .05},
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
require Smokeping::matchers::Avgratio;
require Smokeping::matchers::Medratio;
my $cases = decode_json(do { local $/; <STDIN> });
my @results;
for my $name ('Avgratio', 'Medratio') {
    my $class = "Smokeping::matchers::$name";
    my $matcher = $class->new(historic => 2, current => 2, comparator => '>', percentage => 150);
    for my $values (@$cases) {
        push @results, $matcher->Test({rtt => $values}) ? JSON::PP::true : JSON::PP::false;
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
	if err := json.Unmarshal(output, &expected); err != nil || len(expected) != len(cases)*2 {
		t.Fatalf("SmokePing ratio oracle result %q: %v", output, err)
	}
	for k, name := range []string{"Avgratio", "Medratio"} {
		matcher, err := CompileMatcher(name + "(historic=>2,current=>2,comparator=>'>',percentage=>150)")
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
			if got, want := matcher.Match(nil, values, false), expected[k*len(cases)+i]; got != want {
				t.Errorf("%s %#v: Go=%v Perl=%v", name, fixture, got, want)
			}
		}
	}
}
