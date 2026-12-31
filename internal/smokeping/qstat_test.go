package smokeping

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestQstatProbe(t *testing.T) {
	dir := t.TempDir()
	binary, argsFile := filepath.Join(dir, "qstat"), filepath.Join(dir, "args")
	t.Setenv("QSTAT_ARGS", argsFile)
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$QSTAT_ARGS\"\nprintf '<ping>12</ping>\\n'\nprintf '<ping>99</ping>\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}

	config := fmt.Sprintf(`*** General ***
datadir = /tmp/data
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ Qstat
binary = %s
game = nexuizs
port = 27970
timeout = 3
sourceaddress = 192.0.2.1
sourceport = 9923-9943
*** Targets ***
probe = Qstat
+ site
host = localhost
`, binary)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	defaults := strings.NewReplacer("game = nexuizs\n", "", "timeout = 3\n", "").Replace(config)
	defaultCfg, err := Parse(strings.NewReader(defaults))
	if err != nil || defaultCfg.Probes["Qstat"].Qstat.Game != "q3s" || defaultCfg.Probes["Qstat"].Qstat.Timeout != "5" {
		t.Fatalf("unexpected defaults: %#v %v", defaultCfg.Probes, err)
	}
	p := QstatProbe{Name: "q", Command: binary, Host: "localhost", Count: 3, Interval: 30 * time.Second, Options: cfg.Probes["Qstat"].Qstat}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if msg.Data[0]["loss"] != 0.0 || msg.Data[0]["median"] != 12.0 {
		t.Fatalf("unexpected results: %#v", msg.Data)
	}
	readArgs := func() []string {
		raw, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
	want := []string{"-nocfg", "-xml", "-timeout", "3", "-srcip", "192.0.2.1", "-srcport", "9923-9943", "-nexuizs", "localhost:27970"}
	if got := readArgs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("arguments: %q, want %q", got, want)
	}
	if perl, err := exec.LookPath("perl"); err == nil && smokePingAvailable(t) {
		const oracle = `
use strict;
use warnings;
use IPC::Open3;
use Symbol;
my ($source, $binary) = @ARGV;
open my $f, '<', $source or die $!;
my $text = do { local $/; <$f> };
my ($method) = $text =~ /(sub pinghost\(\$\$\) \{.*?\n\})\n\n/s or die "missing pinghost";
eval "package Oracle; use IPC::Open3; use Symbol; use Carp; $method"; die $@ if $@;
sub Oracle::binary { return $_[0]->{binary} }
sub Oracle::do_debug {}
my $self = bless {binary => $binary, properties => {game => 'nexuizs', port => 27970, timeout => 3, sourceaddress => '192.0.2.1', sourceport => '9923-9943'}}, 'Oracle';
my $value = $self->pinghost({addr => 'localhost'});
die "unexpected latency" unless $value == 0.012;
`
		out, err := exec.Command(perl, "-e", oracle, "../../SmokePing/lib/Smokeping/probes/Qstat.pm", binary).CombinedOutput()
		if err != nil {
			t.Fatalf("Perl oracle: %s (%v)", out, err)
		}
		if got := readArgs(); !reflect.DeepEqual(got, want) {
			t.Fatalf("Perl arguments: %q, want %q", got, want)
		}
	}
	for _, invalid := range [][2]string{{"game = nexuizs", "game = -bad"}, {"port = 27970", "port = 65536"}, {"timeout = 3", "timeout = 301"}, {"sourceaddress = 192.0.2.1", "sourceaddress = ::1"}, {"sourceport = 9923-9943", "sourceport = 100-2"}} {
		bad := strings.Replace(config, invalid[0], invalid[1], 1)
		if _, err := Parse(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted invalid %s", invalid[1])
		}
	}
}

func TestQstatPartialLossAndHostPort(t *testing.T) {
	dir := t.TempDir()
	path, counter, args := filepath.Join(dir, "qstat"), filepath.Join(dir, "counter"), filepath.Join(dir, "args")
	t.Setenv("QSTAT_COUNT", counter)
	t.Setenv("QSTAT_ARGS", args)
	script := `#!/bin/sh
n=0
if [ -f "$QSTAT_COUNT" ]; then read -r n < "$QSTAT_COUNT"; fi
n=$((n + 1))
printf '%s\n' "$n" > "$QSTAT_COUNT"
printf '%s\n' "$@" > "$QSTAT_ARGS"
if [ "$n" = 2 ]; then exit 1; fi
printf '<ping>%s</ping>\n' "$n"
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := QstatProbe{Name: "q", Command: path, Host: "localhost:1234", Count: 3, Interval: time.Second,
		Options: QstatOptions{Game: "q3s", Port: "27970", Timeout: "5"}}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if msg.Data[0]["loss"] != 1.0/3 || msg.Data[0]["median"] != 3.0 {
		t.Fatalf("unexpected partial loss: %#v", msg.Data)
	}
	raw, err := os.ReadFile(args)
	if err != nil || !strings.Contains(string(raw), "\nlocalhost:1234\n") || strings.Contains(string(raw), "27970") {
		t.Fatalf("host port was not preserved: %q %v", raw, err)
	}
}

func TestQstatCycleTimeout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "qstat")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec /bin/sleep 10\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p := QstatProbe{Name: "q", Command: path, Host: "localhost", Count: 3, Interval: 10 * time.Second,
		Options: QstatOptions{Game: "q3s", Timeout: "0"}}
	msg, err := p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != 1.0 {
		t.Fatalf("timeout: %#v %v", msg.Data, err)
	}
}
