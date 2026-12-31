package smokeping

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestTCPPingProbeAgainstSmokePing(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	command := filepath.Join(t.TempDir(), "tcpping")
	script := `#!/bin/sh
if [ "$3" = 1 ]; then
  printf '64 bytes, 2 ms received\nsummary\navg: 1\n'
else
  echo 'example : 4 - 2'
fi
`
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	const oracle = `
use strict;
use warnings;
use JSON::PP;
my ($source, $command) = @ARGV;
open my $fh, '<', $source or die $!;
my $text = do { local $/; <$fh> };
my ($method) = $text =~ /(sub pingone \(\$\)\{.*?\n\})\n\n1;/s or die "missing TCPPing pingone";
{
    package TCPOracle;
    sub pings { return 3; }
    sub do_debug {}
}
eval "package TCPOracle; use IPC::Open3; use Symbol; use Carp; $method";
die $@ if $@;
my $obj = bless {properties=>{binary=>$command}, pingfactor=>500}, 'TCPOracle';
my @times = $obj->pingone({addr=>'example', vars=>{port=>443}});
print encode_json([map { 0+$_ } @times]);
`
	cmd := exec.Command(perl, "-e", oracle, filepath.Join("..", "..", "SmokePing", "lib", "Smokeping", "probes", "TCPPing.pm"), command)
	output, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Fatalf("TCPPing Perl oracle: %v: %s", err, exit.Stderr)
		}
		t.Fatal(err)
	}
	var expected []float64
	if err := json.Unmarshal(output, &expected); err != nil {
		t.Fatal(err)
	}
	p := TCPPingProbe{Name: "tcp", Command: command, Host: "example", Count: 3, Port: 443, Interval: time.Second}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := msg.Data[0]["data"].([]float64)
	if len(expected) != len(got) {
		t.Fatalf("Go=%v Perl=%v", got, expected)
	}
	for i := range got {
		if got[i]/1000 != expected[i] {
			t.Errorf("Go=%v Perl=%v", got, expected)
		}
	}
}
