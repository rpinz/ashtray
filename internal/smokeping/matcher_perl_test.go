package smokeping

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMatchersAgainstSmokePing(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl is unavailable")
	}
	type fixture struct {
		Name     string         `json:"name"`
		Params   map[string]int `json:"params"`
		Values   []any          `json:"values"`
		Previous bool           `json:"previous"`
	}
	var cases []fixture
	for _, name := range []string{"CheckLoss", "CheckLatency", "ConsecutiveLoss"} {
		params := map[string]int{"l": 50, "x": 2}
		if name == "ConsecutiveLoss" {
			params = map[string]int{"pctlossraise": 50, "stepsraise": 2, "pctlossclear": 25, "stepsclear": 3}
		}
		for _, values := range [][]any{{"S", nil}, {nil, 0}, {0, 60}, {50, 60}, {0, 0, 0}, {60, 60, 60}} {
			if name == "CheckLatency" {
				converted := make([]any, len(values))
				for i, value := range values {
					if n, ok := value.(int); ok {
						converted[i] = float64(n) / 1000
					} else {
						converted[i] = value
					}
				}
				values = converted
			}
			for _, previous := range []bool{false, true} {
				cases = append(cases, fixture{name, params, values, previous})
			}
		}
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
my $cases = decode_json(do { local $/; <STDIN> });
my @results;
for my $case (@$cases) {
    my $name = $case->{name};
    require "Smokeping/matchers/$name.pm";
    my $class = "Smokeping::matchers::$name";
    my $matcher = $class->new(%{$case->{params}});
    my $data = {loss => $case->{values}, rtt => $case->{values}, prevmatch => $case->{previous} ? 1 : 0};
    my $got = $matcher->Test($data);
    push @results, $got ? JSON::PP::true : JSON::PP::false;
}
print encode_json(\@results);
`
	cmd := exec.Command(perl, "-e", script, filepath.Join("..", "..", "SmokePing", "lib"))
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("SmokePing matcher oracle: %v", err)
	}
	var expected []bool
	if err := json.Unmarshal(output, &expected); err != nil || len(expected) != len(cases) {
		t.Fatalf("SmokePing matcher oracle result %q: %v", output, err)
	}
	for i, tc := range cases {
		pattern := tc.Name + "(l=>50,x=>2)"
		if tc.Name == "ConsecutiveLoss" {
			pattern = "ConsecutiveLoss(pctlossraise=>50,stepsraise=>2,pctlossclear=>25,stepsclear=>3)"
		}
		matcher, err := CompileMatcher(pattern)
		if err != nil {
			t.Fatal(err)
		}
		var values []AlertValue
		for _, raw := range tc.Values {
			switch value := raw.(type) {
			case nil:
				values = append(values, AlertValue{Unknown: true})
			case string:
				values = append(values, AlertValue{Startup: true})
			case int:
				values = append(values, AlertValue{Value: float64(value)})
			case float64:
				values = append(values, AlertValue{Value: value * 1000})
			}
		}
		if got := matcher.Match(values, values, tc.Previous); got != expected[i] {
			t.Errorf("%s %#v previous=%v: Go=%v Perl=%v", tc.Name, tc.Values, tc.Previous, got, expected[i])
		}
	}
}
