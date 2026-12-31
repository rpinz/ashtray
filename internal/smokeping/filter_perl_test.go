package smokeping

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFiltersAgainstSmokePing(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	cases := [][]string{
		{"/site1/"}, {"!/site1/"}, {"/site1/router$", "/site2/"},
		{"!/site1", "!/site2"}, {"/site1|router$"},
	}
	input, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	const script = `
use strict;
use warnings;
use JSON::PP;
my $path = shift @ARGV;
open my $fh, '<', $path or die $!;
my $text = do { local $/; <$fh> };
my ($method) = $text =~ /(sub check_filter \(\$\$\) \{.*?\n\})\n\nsub add_targets/s or die "missing check_filter";
my %opt;
eval $method;
die $@ if $@;
my $cases = decode_json(do { local $/; <STDIN> });
my @output;
for my $filters (@$cases) {
    $opt{filter} = $filters;
    for my $target ('site1/router', 'site1/nested/server', 'site2/router') {
        push @output, check_filter({General=>{datadir=>'/data'}}, "/data/$target") ? JSON::PP::true : JSON::PP::false;
    }
}
print encode_json(\@output);
`
	cmd := exec.Command(perl, "-e", script, filepath.Join("..", "..", "SmokePing", "lib", "Smokeping.pm"))
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Fatalf("Perl filter oracle: %v: %s", err, exit.Stderr)
		}
		t.Fatal(err)
	}
	var expected []bool
	if err := json.Unmarshal(output, &expected); err != nil || len(expected) != len(cases)*3 {
		t.Fatalf("Perl filter output %q: %v", output, err)
	}
	cfg, err := Parse(strings.NewReader(minimalConfig))
	if err != nil {
		t.Fatal(err)
	}
	for i, filters := range cases {
		filtered, err := FilterTargets(cfg, filters)
		if err != nil {
			t.Fatal(err)
		}
		selected := make(map[string]bool)
		for _, target := range filtered.Targets {
			selected[target.Path] = true
		}
		for j, target := range cfg.Targets {
			if got, want := selected[target.Path], expected[i*3+j]; got != want {
				t.Errorf("filters %v target %s: Go=%v Perl=%v", filters, target.Path, got, want)
			}
		}
	}
}
