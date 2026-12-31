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

func TestNFSpingProbe(t *testing.T) {
	dir := t.TempDir()
	path, argsFile := filepath.Join(dir, "nfsping"), filepath.Join(dir, "args")
	t.Setenv("NFSPING_ARGS", argsFile)
	script := `#!/bin/sh
if [ "$2" = 1 ]; then
  printf 'reply 2 ms received\nsummary\navg: 1\n'
  exit 0
fi
printf '%s\n' "$@" > "$NFSPING_ARGS"
echo '192.0.2.1 : 99 4 - 2' >&2
exit 1
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	timeout, hostinterval := 1500, 2500
	p := NFSpingProbe{Name: "nfs", Command: path, Host: "192.0.2.1", Count: 3, Interval: time.Second,
		MinIntervalMillis: 10, TimeoutMillis: &timeout, HostIntervalMillis: &hostinterval, BlazeMode: true, TCP: true}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	row := msg.Data[0]
	if row["loss"] != 1.0/3 || row["min"] != 4.0 || row["median"] != 8.0 || row["max"] != 8.0 {
		t.Fatalf("unexpected result: %#v", row)
	}
	want := []string{"-C", "4", "-q", "-t1500", "-i10", "-p2500", "-T", "192.0.2.1"}
	readArgs := func() []string {
		raw, err := os.ReadFile(argsFile)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
	if got := readArgs(); !reflect.DeepEqual(got, want) {
		t.Fatalf("arguments: %q, want %q", got, want)
	}
	if perl, err := exec.LookPath("perl"); err == nil && smokePingAvailable(t) {
		const oracle = `
use strict;
use warnings;
use IPC::Open3;
use Symbol;
use Carp;
my ($source, $binary) = @ARGV;
open my $f, '<', $source or die $!;
my $text = do { local $/; <$f> };
my ($method) = $text =~ /(sub ping \(\$\)\{.*?\n\})\n\nsub probevars/s or die "missing ping";
eval "package Oracle; use IPC::Open3; use Symbol; use Carp; $method"; die $@ if $@;
sub Oracle::binary { $_[0]->{binary} }
sub Oracle::addresses { ['192.0.2.1'] }
sub Oracle::increment_rounds_count {}
sub Oracle::do_debug {}
sub Oracle::pings { 3 }
my $self = bless {binary => $binary, pingfactor => 500, properties => {timeout => 1.5, mininterval => .01, hostinterval => 2.5, tcp => 'true', blazemode => 'true'}, addrlookup => {'192.0.2.1' => ['192.0.2.1']}}, 'Oracle';
$self->ping;
my $times = $self->{rtts}{'192.0.2.1'};
die "unexpected latency" unless @$times == 2 && $times->[0] == 0.004 && $times->[1] == 0.008;
`
		out, err := exec.Command(perl, "-e", oracle, "../../SmokePing/lib/Smokeping/probes/NFSping.pm", path).CombinedOutput()
		if err != nil {
			t.Fatalf("Perl oracle: %s (%v)", out, err)
		}
		if got := readArgs(); !reflect.DeepEqual(got, want) {
			t.Fatalf("Perl arguments: %q, want %q", got, want)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Once(ctx); err != context.Canceled {
		t.Fatalf("cancelled: %v", err)
	}
}

func TestNFSpingConfig(t *testing.T) {
	config := strings.Replace(minimalConfig, "+ FPing\nbinary = /usr/bin/fping", "+ NFSping\nbinary = /usr/bin/nfsping\ntcp = true\nblazemode = true\nhostinterval = 1.5", 1)
	config = strings.Replace(config, "probe = FPing", "probe = NFSping", 1)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}

	p := cfg.Probes["NFSping"]
	if !p.NFSTCP || !p.BlazeMode || p.MinIntervalMillis != 10 || p.HostIntervalMillis == nil || *p.HostIntervalMillis != 1500 {
		t.Fatalf("unexpected options: %#v", p)
	}
	for _, invalid := range []string{
		strings.Replace(config, "tcp = true", "tcp = yes", 1),
		strings.Replace(config, "tcp = true", "usestdout = true", 1),
		strings.Replace(config, "probe = NFSping", "probe = NFSping\npings = 4", 1),
	} {
		if _, err := Parse(strings.NewReader(invalid)); err == nil {
			t.Error("accepted unsupported NFSping configuration")
		}
	}

}

func TestNFSpingRejectsCommandFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nfsping")
	script := "#!/bin/sh\nif [ \"$2\" = 1 ]; then exit 0; fi\necho 'invalid option' >&2\nexit 3\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := NFSpingProbe{Name: "nfs", Command: path, Host: "localhost", Count: 3, Interval: time.Second}
	if _, err := p.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "invalid option") {
		t.Fatalf("command failure was not reported: %v", err)
	}
}
