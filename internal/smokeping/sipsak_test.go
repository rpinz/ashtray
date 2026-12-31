package smokeping

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func TestSipSakOracleAndArguments(t *testing.T) {
	dir := t.TempDir()
	path, args := filepath.Join(dir, "sipsak"), filepath.Join(dir, "args")
	t.Setenv("SIPSAK_ARGS", args)
	script := `#!/bin/sh
printf '%s\n' "$@" > "$SIPSAK_ARGS"
printf 'header\n** reply provisional received after 1.5 ms \n** reply final received after 9 ms \n** reply provisional received after 3 ms \n** reply final received after 8.25 ms \n'
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := SipSakProbe{Name: "sip", Command: path, Host: "example.com", Count: 3, Interval: time.Second,
		Options: SipSakOptions{User: "alice", Port: 5061, Timeout: time.Second}}
	for _, tc := range []struct {
		keep bool
		want []float64
	}{{false, []float64{1.5, 3}}, {true, []float64{8.25, 9}}} {
		p.Options.KeepSecond = tc.keep
		msg, err := p.Once(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if got := msg.Data[0]["data"]; !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("samples: %v, want %v", got, tc.want)
		}
		if msg.Data[0]["loss"] != 1.0/3 {
			t.Fatalf("loss: %v", msg.Data[0]["loss"])
		}
		if perl, err := exec.LookPath("perl"); err == nil && smokePingAvailable(t) {
			const oracle = `
use strict; use warnings; use IO::Select;
my ($source, $binary, $keep) = @ARGV;
open my $f, '<', $source or die $!;
my $text = do { local $/; <$f> };
my ($method) = $text =~ /(sub pingone \{.*?\n\})\n\nsub probevars/s or die "missing pingone";
eval "package Oracle; use IO::Select; $method"; die $@ if $@;
sub Oracle::pings { 3 }
sub Oracle::do_debug {}
my $self = bless {properties => {binary => $binary}}, 'Oracle';
my @r = $self->pingone({addr => 'example.com', vars => {user => 'alice', port => 5061, keep_second => $keep, sipsak_timeout => 2}});
print join(',', map { $_ * 1000 } @r);
`
			keep := "no"
			if tc.keep {
				keep = "yes"
			}
			out, err := exec.Command(perl, "-e", oracle, "../../SmokePing/lib/Smokeping/probes/SipSak.pm", path, keep).CombinedOutput()
			if err != nil {
				t.Fatalf("Perl oracle: %s (%v)", out, err)
			}
			expected := "1.5,3"
			if tc.keep {
				expected = "8.25,9"
			}
			if string(out) != expected {
				t.Fatalf("Perl oracle: %s", out)
			}
		}
		raw, err := os.ReadFile(args)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := strings.Split(strings.TrimSpace(string(raw)), "\n"), []string{"-vv", "-A", "3", "-s", "sip:alice@example.com:5061"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("args: %v, want %v", got, want)
		}
	}
}

func TestSipSakFailuresAndMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sipsak")
	p := SipSakProbe{Name: "sip", Command: path, Host: "example.com", Count: 3, Interval: time.Second, Options: SipSakOptions{Timeout: 100 * time.Millisecond}}
	write := func(script string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("printf '** reply final received after 7 ms \\n** reply provisional received and 1.25 ms \\n'\n")
	msg, err := p.Once(context.Background())
	if err != nil || !reflect.DeepEqual(msg.Data[0]["data"], []float64{1.25, 7}) {
		t.Fatalf("unfiltered samples: %#v %v", msg, err)
	}
	write("printf 'no replies\\n'\n")
	msg, err = p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != 1.0 {
		t.Fatalf("no replies: %#v %v", msg, err)
	}
	write("printf '** reply received after 2 ms \\n** reply malformed\\n'\n")
	msg, err = p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != 2.0/3 {
		t.Fatalf("missing samples: %#v %v", msg, err)
	}
	write("printf '** reply provisional received after 1 ms \\n** reply provisional received after 2 ms \\n** reply provisional received after 3 ms \\n** reply provisional received after 4 ms \\n'\n")
	if _, err := p.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("excess: %v", err)
	}
	write("echo bad >&2; exit 2\n")
	if msg, err := p.Once(context.Background()); err != nil || msg.Data[0]["loss"] != 1.0 {
		t.Fatalf("failed probe should report loss: %#v %v", msg, err)
	}
	write("exec sleep 2\n")
	if msg, err := p.Once(context.Background()); err != nil || msg.Data[0]["loss"] != 1.0 {
		t.Fatalf("timed-out probe should report loss: %#v %v", msg, err)
	}
	write("printf '** reply received after 2 ms \\n'\nexec sleep 2\n")
	if msg, err := p.Once(context.Background()); err != nil || msg.Data[0]["loss"] != 2.0/3 {
		t.Fatalf("timed-out probe lost its partial replies: %#v %v", msg, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Once(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	write("head -c 17000000 /dev/zero\n")
	p.Options.Timeout = 5 * time.Second
	if _, err := p.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "output exceeds") {
		t.Fatalf("overflow: %v", err)
	}
	p.Command = filepath.Join(dir, "missing")
	if _, err := p.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "failed") {
		t.Fatalf("missing executable: %v", err)
	}
}

func TestSipSakConfig(t *testing.T) {
	config := strings.Replace(minimalConfig, "+ FPing\nbinary = /usr/bin/fping", "+ SipSak\nstep = 30\npings = 4", 1)
	config = strings.Replace(config, "probe = FPing", "probe = SipSak\nuser = alice\nport = 5061\nkeep_second = yes\nsipsak_timeout = 1.25\npings = 5", 1)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Probes["SipSak"].Binary != "/usr/bin/sipsak" || cfg.Targets[0].Pings != 5 ||
		cfg.Targets[0].SipSak != (SipSakOptions{User: "alice", Port: 5061, KeepSecond: true, Timeout: 1250 * time.Millisecond}) {
		t.Fatalf("configuration: %#v %#v", cfg.Probes["SipSak"], cfg.Targets[0])
	}
	for _, replacement := range []string{"params = --password=x", "user = x@evil", "port = 0", "keep_second = true", "sipsak_timeout = 0", "sipsak_timeout = 301", "sipsak_timeout = NaN"} {
		bad := strings.Replace(config, "user = alice\nport = 5061\nkeep_second = yes\nsipsak_timeout = 1.25", replacement, 1)
		if _, err := Parse(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %q", replacement)
		}
	}
	if _, err := Parse(strings.NewReader(strings.Replace(config, "step = 30", "params = --help", 1))); err == nil {
		t.Fatal("accepted probe params")
	}
	if _, err := Parse(strings.NewReader(strings.Replace(config, "router.example.net", "user@example.net", 1))); err == nil {
		t.Fatal("accepted unsafe SIP host")
	}
	override := strings.Replace(config, "host = router.example.net", "host = router.example.net\nuser = bob\nkeep_second = no\npings = 3", 1)
	cfg, err = Parse(strings.NewReader(override))
	if err != nil || cfg.Targets[0].SipSak.User != "bob" || cfg.Targets[0].SipSak.KeepSecond || cfg.Targets[0].Pings != 3 || cfg.Targets[1].SipSak.User != "alice" {
		t.Fatalf("inheritance: %#v %v", cfg.Targets, err)
	}
	wrongProbe := strings.Replace(minimalConfig, "probe = FPing", "probe = FPing\nkeep_second = yes", 1)
	if _, err := Parse(strings.NewReader(wrongProbe)); err == nil {
		t.Fatal("accepted SipSak settings on FPing")
	}
}

func TestSipSakRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sipsak")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '** reply received after 1 ms \\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p := SipSakProbe{Name: "sip", Command: path, Host: "example.com", Count: 3, Interval: time.Second, Options: SipSakOptions{Timeout: time.Second}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	emitted := 0
	err := p.Run(ctx, func(m message.Message) error {
		emitted++
		if m.Source != p.Name || m.Data[0]["loss"] != 2.0/3 {
			t.Errorf("unexpected scheduled sample: %#v", m)
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || emitted != 1 {
		t.Fatalf("run: %v, %d emissions", err, emitted)
	}
}
