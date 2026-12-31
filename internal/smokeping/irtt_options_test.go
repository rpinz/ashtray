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

func TestIRTTTargetOptions(t *testing.T) {
	config := strings.Replace(minimalConfig, "+ FPing\nbinary = /usr/bin/fping", "+ IRTT\nbinary = /usr/bin/irtt", 1)
	config = strings.Replace(config, "probe = FPing", "probe = IRTT\ninterval = 0.1\nipversion = 4\ndscp = 0x2e\nlength = 100\nfill = pattern:1234\nserverfill = rand\nlocaladdr = 127.0.0.1:0", 1)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	options := cfg.Targets[0].IRTT
	if options.IPVersion != "4" || options.DSCP != "0x2e" || options.Length != 100 ||
		options.Fill != "pattern:1234" || options.ServerFill != "rand" || options.LocalAddress != "127.0.0.1:0" {
		t.Fatalf("unexpected inherited options: %#v", options)
	}
	dir := t.TempDir()
	path, argsFile := filepath.Join(dir, "irtt"), filepath.Join(dir, "args")
	t.Setenv("IRTT_OPTIONS_ARGS", argsFile)
	script := `#!/bin/sh
printf '%s\n' "$@" > "$IRTT_OPTIONS_ARGS"
echo '{"round_trips":[{"lost":"false","delay":{"rtt":1000000}}]}'
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := IRTTProbe{Name: "irtt", Command: path, Host: "localhost", Count: 3, Interval: time.Second, Options: options}
	if _, err := p.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"client", "-i", "0.1s", "-d", "0.3s", "-Q", "--clock=monotonic", "--tstamp=midpoint", "--stats=none", "-o", "-", "-l", "100", "--dscp=0x2e", "--fill=pattern:1234", "--sfill=rand", "--local=127.0.0.1:0", "-4", "localhost"}
	if got := strings.Split(strings.TrimSpace(string(data)), "\n"); !reflect.DeepEqual(got, want) {
		t.Fatalf("arguments = %q; want %q", got, want)
	}
	if perl, err := exec.LookPath("perl"); err == nil && smokePingAvailable(t) {
		const oracle = `
use strict; use warnings;
my ($source, $binary) = @ARGV;
open my $f, '<', $source or die $!;
my $text = do { local $/; <$f> };
my ($method) = $text =~ /(sub run_irtt \(\$\$\) \{.*?\n\})\n\nsub nstos/s or die "missing run_irtt";
eval "package Oracle; use IPC::Open2 qw(open2); use Symbol qw(gensym); use Time::HiRes qw(usleep); $method"; die $@ if $@;
sub Oracle::pings { 3 }
sub Oracle::do_debug {}
my $self = bless {properties => {binary => $binary}}, 'Oracle';
$self->run_irtt({addr => 'localhost', vars => {metric => 'rtt', interval => 0.1, dscp => '0x2e', length => 100, fill => 'pattern:1234', serverfill => 'rand', localaddr => '127.0.0.1:0', ipversion => 4}});
`
		output, err := exec.Command(perl, "-e", oracle, "../../SmokePing/lib/Smokeping/probes/IRTT.pm", path).CombinedOutput()
		if err != nil {
			t.Fatalf("Perl oracle: %s (%v)", output, err)
		}
		data, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Split(strings.TrimSpace(string(data)), "\n"); !reflect.DeepEqual(got, want) {
			t.Fatalf("Perl arguments = %q; want %q", got, want)
		}
	}
}
