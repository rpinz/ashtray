package smokeping

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestEchoPingConfig(t *testing.T) {
	config := `*** General ***
datadir = /tmp/data
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ EchoPing
*** Targets ***
probe = EchoPing
timeout = 3
waittime = 0.2
size = 64
udp = yes
fill = x
priority = 2
tos = 0xa0
ipversion = 4
+ site
host = localhost
`
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	opts := cfg.Targets[0].EchoPing
	if cfg.Probes["EchoPing"].Binary != "/usr/bin/echoping" || opts.Timeout != "3" ||
		opts.WaitTime != "0.2" || opts.Size != "64" || !opts.UDP || opts.Fill != "x" ||
		opts.Priority != "2" || opts.TOS != "0xa0" || opts.IPVersion != "4" {
		t.Fatalf("unexpected EchoPing options: %+v", opts)
	}
	withoutIPVersion := strings.Replace(config, "ipversion = 4\n", "", 1)
	cfg, err = Parse(strings.NewReader(withoutIPVersion))
	if err != nil || cfg.Targets[0].EchoPing.Fill != "x" || !cfg.Targets[0].EchoPing.UDP {
		t.Fatalf("EchoPing options lost without ipversion: %+v %v", cfg.Targets, err)
	}
	for _, invalid := range []string{"extraopts = -x", "fill = xx", "ipversion = 5", "tos = 0x100"} {
		input := strings.Replace(config, "+ site", invalid+"\n+ site", 1)
		if strings.HasPrefix(invalid, "fill") {
			input = strings.Replace(config, "fill = x", invalid, 1)
		} else if strings.HasPrefix(invalid, "ipversion") {
			input = strings.Replace(config, "ipversion = 4", invalid, 1)
		} else if strings.HasPrefix(invalid, "tos") {
			input = strings.Replace(config, "tos = 0xa0", invalid, 1)
		}
		if _, err := Parse(strings.NewReader(input)); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
}

func TestEchoPingAgainstPerl(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "echoping")
	argsFile := filepath.Join(dir, "args")
	t.Setenv("ECHO_ARGS_FILE", argsFile)
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$ECHO_ARGS_FILE\"\nprintf 'Elapsed time: 0.020 seconds\\n'\nprintf 'Elapsed time: 0.010 seconds\\n' >&2\nexit 1\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := EchoPingProbe{Name: "echo", Host: "example.com", Command: binary, Count: 3, Interval: time.Second,
		Options: EchoPingOptions{Timeout: "5", WaitTime: "0.2", Size: "64", Fill: "x", Priority: "2", TOS: "0xa0", IPVersion: "4", UDP: true}}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-t", "5", "-w", "0.2", "-s", "64", "-P", "0xa0", "-p", "2", "-f", "x", "-4", "-u", "-n", "3", "example.com"}
	if got := strings.Fields(string(args)); !reflect.DeepEqual(got, want) {
		t.Fatalf("arguments: %q, want %q", got, want)
	}
	const oracle = `
use strict;
use warnings;
use Carp;
my ($source, $binary) = @ARGV;
open my $fh, '<', $source or die $!;
my $text = do { local $/; <$fh> };
my ($method) = $text =~ /(sub pingone \{.*?\n\})\n\nsub probevars/s or die "missing pingone";
{ package Oracle; sub make_commandline { $binary } sub do_debug {} sub do_log {} sub rounds_count { 1 } }
eval "package Oracle; use Carp; $method"; die $@ if $@;
my $obj = bless {}, 'Oracle';
my @times = $obj->pingone({addr=>'example.com'});
print join(',', @times);
`
	cmd := exec.Command(perl, "-e", oracle, "../../SmokePing/lib/Smokeping/probes/EchoPing.pm", binary)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Perl oracle: %v: %s", err, out)
	}
	if strings.TrimSpace(string(out)) != "0.010,0.020" || msg.Data[0]["loss"] != float64(1.0/3) ||
		msg.Data[0]["median"] != float64(20) {
		t.Fatalf("Perl=%q Go=%#v", out, msg.Data[0])
	}
}
