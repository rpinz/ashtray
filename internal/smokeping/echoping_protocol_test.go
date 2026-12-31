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

func TestEchoPingIcpAndSmtp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "args")
	t.Setenv("ECHO_ARGS_FILE", path)
	binary := filepath.Join(dir, "echoping")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$ECHO_ARGS_FILE\"\nprintf 'Elapsed time: 0.1 seconds\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	const template = `*** General ***
datadir = /tmp/data
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ PROBE
*** Targets ***
probe = PROBE
OPTIONS
+ site
host = localhost
`
	const oracle = `
use strict;
use warnings;
my ($source) = @ARGV;
open my $fh, '<', $source or die $!;
my $text = do { local $/; <$fh> };
my ($m) = $text =~ /(sub proto_args \{.*?\n\})\n\nsub ProbeDesc/s or die "missing proto_args";
eval "package Oracle; $m"; die $@ if $@;
my $obj = bless {}, 'Oracle';
print join("\n", $obj->proto_args({vars=>{url=>'http://example.org/'}}));
`
	for _, mode := range []string{"EchoPingIcp", "EchoPingSmtp"} {
		t.Run(mode, func(t *testing.T) {
			options := ""
			proto := []string{"-S"}
			if mode == "EchoPingIcp" {
				options = "url = http://example.org/"
				proto = []string{"-i", "http://example.org/"}
			}
			input := strings.ReplaceAll(strings.Replace(template, "OPTIONS", options, 1), "PROBE", mode)
			cfg, err := Parse(strings.NewReader(input))
			if err != nil {
				t.Fatal(err)
			}
			opts := cfg.Targets[0].EchoPing
			if opts.Timeout != "5" {
				t.Fatalf("wrong timeout: %+v", opts)
			}
			p := EchoPingProbe{Name: "probe", Command: binary, Host: "localhost", Count: 1, Interval: time.Second, Options: opts}
			if _, err := p.Once(context.Background()); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			want := append([]string{"-t", "5"}, proto...)
			want = append(want, "-n", "1", "localhost")
			if got := strings.Split(strings.TrimSpace(string(raw)), "\n"); !reflect.DeepEqual(got, want) {
				t.Fatalf("arguments: %q, want %q", got, want)
			}
			if perl, err := exec.LookPath("perl"); err == nil && smokePingAvailable(t) {
				result, err := exec.Command(perl, "-e", oracle, "../../SmokePing/lib/Smokeping/probes/"+mode+".pm").CombinedOutput()
				if err != nil || !reflect.DeepEqual(strings.Split(string(result), "\n"), proto) {
					t.Fatalf("Perl protocol flags: %q %v", result, err)
				}
			}
			for _, invalid := range []string{"udp = no", "fill = x", "size = 10", "accept_redirects = yes"} {
				if _, err := Parse(strings.NewReader(strings.Replace(input, "+ site", invalid+"\n+ site", 1))); err == nil {
					t.Errorf("accepted %q for %s", invalid, mode)
				}
			}
			if mode == "EchoPingIcp" {
				if _, err := Parse(strings.NewReader(strings.Replace(input, options, "", 1))); err == nil {
					t.Error("accepted ICP without mandatory URL")
				}
			}
		})
	}
}
