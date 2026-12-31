package smokeping

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPatternsAgainstSmokePing(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl is unavailable")
	}
	cases := []struct {
		Kind    string `json:"kind"`
		Pattern string `json:"pattern"`
		Values  []any  `json:"values"`
	}{
		{"loss", "==0%,>20%,>=20%", []any{0, 40, 20}},
		{"loss", ">45%<=55%", []any{45}},
		{"loss", ">45%<=55%", []any{55}},
		{"rtt", "==S,==U", []any{"S", nil}},
		{"rtt", "==*,!=U,>=100", []any{nil, "S", .1}},
		{"rtt", "<10,>=100", []any{.005, .100}},
		{"rtt", "<10,>=100", []any{.005}},
		{"rtt", "!=U", []any{nil}},
		{"loss", ">0%,*3*,>0%", []any{10, 10}},
		{"loss", ">0%,*3*,>0%", []any{10, 0, 10}},
		{"loss", ">0%,*3*,>0%", []any{10, 0, 0, 10}},
		{"loss", ">0%,*3*,>0%", []any{10, 0, 0, 0, 10}},
		{"loss", ">0%,*3*,>0%,*3*,>0%", []any{10, 0, 10, 0, 10}},
		{"loss", "==0%,>0%,*3*,>0%,==0%", []any{0, 10, 0, 0, 10, 0}},
		{"rtt", "==S,*3*,==U", []any{"S", .1, nil}},
		{"rtt", "==U,*3*,==*", []any{nil, .1, nil, .1}},
	}
	for _, pattern := range []string{">0%,*3*,>0%", ">0%,*2*,>0%,*3*,>0%"} {
		for length := 1; length <= 7; length++ {
			for bits := 0; bits < 1<<length; bits++ {
				values := make([]any, length)
				for i := range values {
					values[i] = (bits >> i & 1) * 10
				}
				cases = append(cases, struct {
					Kind    string `json:"kind"`
					Pattern string `json:"pattern"`
					Values  []any  `json:"values"`
				}{"loss", pattern, values})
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
sub do_debuglog {}
sub min { $_[0] < $_[1] ? $_[0] : $_[1] }
open my $fh, '<', $ARGV[0] or die $!;
my $source = do { local $/; <$fh> };
my $start = index($source, 'sub init_alerts ($){');
my $end = index($source, "\nsub check_filter", $start);
die "init_alerts not found" if $start < 0 or $end < 0;
eval substr($source, $start, $end - $start);
die $@ if $@;
my $cases = decode_json(do { local $/; <STDIN> });
my @results;
for my $case (@$cases) {
    my $alert = {type => $case->{kind}, pattern => $case->{pattern}};
    init_alerts({Alerts => {test => $alert}});
    my $got = $alert->{sub}->({$case->{kind} => $case->{values}});
    push @results, $got ? JSON::PP::true : JSON::PP::false;
}
print encode_json(\@results);
`
	cmd := exec.Command(perl, "-e", script, filepath.Join("..", "..", "SmokePing", "lib", "Smokeping.pm"))
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("SmokePing pattern oracle: %v: %s", err, output)
	}
	var expected []bool
	if err := json.Unmarshal(output, &expected); err != nil || len(expected) != len(cases) {
		t.Fatalf("SmokePing pattern oracle result %q: %v", output, err)
	}
	for i, tc := range cases {
		pattern, err := CompilePattern(tc.Kind, tc.Pattern)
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
				if tc.Kind == "rtt" {
					value *= 1000
				}
				values = append(values, AlertValue{Value: value})
			}
		}
		if got := pattern.Match(values); got != expected[i] {
			t.Errorf("%s %q: Go=%v Perl=%v", tc.Kind, tc.Pattern, got, expected[i])
		}
	}
}
