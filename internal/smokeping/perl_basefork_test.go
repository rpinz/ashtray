package smokeping

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func perlBaseforkFixture(t *testing.T) string {
	t.Helper()
	if os.Getenv("PERL_CGI_LIB") == "" {
		t.Skip("set retained Perl/RRD fixture paths for the basefork oracle")
	}
	for _, name := range []string{"PERL_GRAMMAR_LIB", "PERL_HMAC_LIB", "PERL_DNS_LIB", "RRDS_PERL_LIB", "RRDTOOL_LIB_DIR"} {
		if os.Getenv(name) == "" {
			t.Fatalf("set %s for the basefork oracle", name)
		}
	}
	t.Setenv("PERL5LIB", strings.Join([]string{os.Getenv("PERL_CGI_LIB"), os.Getenv("PERL_GRAMMAR_LIB"),
		os.Getenv("PERL_HMAC_LIB"), os.Getenv("PERL_DNS_LIB"), os.Getenv("RRDS_PERL_LIB"), os.Getenv("PERL5LIB")}, string(os.PathListSeparator)))
	t.Setenv("LD_LIBRARY_PATH", os.Getenv("RRDTOOL_LIB_DIR")+string(os.PathListSeparator)+os.Getenv("LD_LIBRARY_PATH"))
	t.Setenv("LC_ALL", "C")
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	return perl
}

func TestPerlBaseforkBatchBarrier(t *testing.T) {
	perl := perlBaseforkFixture(t)
	logfile := filepath.Join(t.TempDir(), "events")
	const script = `
use strict; use warnings;
use Smokeping::probes::basefork;
use Time::HiRes qw(sleep);
{ package Fixture;
  our @ISA = ('Smokeping::probes::basefork');
  sub targets { return [map { { addr => $_, tree => $_, vars => { timeout => 1 } } } qw(a b c d)] }
  sub pings { return 3 }
  sub do_debug {}
  sub pingone {
    my ($self, $target) = @_;
    open my $start, '>>', $ARGV[0] or die $!;
    print $start "start $target->{addr}\n"; close $start;
    if ($target->{addr} eq 'c') {
      my $deadline = Time::HiRes::time() + 2;
      while (1) {
        open my $events, '<', $ARGV[0] or die $!;
        my $done = grep { $_ eq "end d\n" } <$events>;
        close $events;
        last if $done;
        die "other child did not finish" if Time::HiRes::time() > $deadline;
        Time::HiRes::sleep(0.01);
      }
      Time::HiRes::sleep(0.1);
    }
    open my $end, '>>', $ARGV[0] or die $!;
    print $end "end $target->{addr}\n"; close $end;
    return 0.001;
  }
}
my $probe = bless { properties => { forks => 2, timeout => 1 }, rounds_count => 0 }, 'Fixture';
$probe->ping;
die "missing results" unless keys(%{$probe->{rtts}}) == 4;
`
	output, err := exec.Command(perl, "-I../../SmokePing/lib", "-e", script, logfile).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl basefork fixture: %v: %s", err, output)
	}
	events, err := os.ReadFile(logfile)
	if err != nil {
		t.Fatal(err)
	}
	text := string(events)
	for _, line := range []string{"start a\n", "start b\n", "start c\n", "start d\n", "end a\n", "end b\n", "end c\n", "end d\n"} {
		if strings.Count(text, line) != 1 {
			t.Fatalf("unexpected basefork events: %q", text)
		}
	}
	if strings.Index(text, "end c\n") > strings.Index(text, "start b\n") ||
		strings.Index(text, "end d\n") > strings.Index(text, "start b\n") ||
		strings.Index(text, "end c\n") > strings.Index(text, "start a\n") ||
		strings.Index(text, "end d\n") > strings.Index(text, "start a\n") ||
		strings.Index(text, "end d\n") > strings.Index(text, "end c\n") {
		t.Fatalf("Perl basefork did not enforce its batch barrier: %q", text)
	}
}

func TestPerlBaseforkBatchDeadline(t *testing.T) {
	perl := perlBaseforkFixture(t)
	logfile := filepath.Join(t.TempDir(), "events")
	readyfile := filepath.Join(t.TempDir(), "ready")
	const script = `
use strict; use warnings;
use Smokeping::probes::basefork;
use Time::HiRes qw(sleep);
{ package Fixture;
  our @ISA = ('Smokeping::probes::basefork');
  sub targets {
    return [map { { addr => $_, tree => $_, vars => { timeout => $_ eq 'a' ? 2 : 1 } } } qw(a b c d)]
  }
  sub pings { return $_[1]{addr} eq 'b' ? 2 : 1 }
  sub do_debug {}
  sub do_log {
    open my $events, '>>', $ARGV[0] or die $!;
    print $events "timeout $_[1]\n"; close $events;
  }
  sub pingone {
    my ($self, $target) = @_;
    die "child did not create its own process group" unless getpgrp(0) == $$;
    open my $events, '>>', $ARGV[0] or die $!;
    print $events "start $target->{addr}\n"; close $events;
    if ($target->{addr} eq 'c') {
      my $child = fork();
      die "cannot fork fixture descendant: $!" unless defined $child;
      if (!$child) {
        die "descendant has wrong process group" unless getpgrp(0) == getppid();
        $SIG{TERM} = sub {
          open my $log, '>>', $ARGV[0] or die $!;
          print $log "descendant terminated\n"; close $log;
          exit 0;
        };
        open my $ready, '>', $ARGV[1] or die $!;
        close $ready;
        Time::HiRes::sleep(9);
        exit 1;
      }
      $SIG{TERM} = sub {
        my $reaped = waitpid($child, 0);
        open my $log, '>>', $ARGV[0] or die $!;
        print $log "descendant reaped\n" if $reaped == $child;
        close $log;
        exit 0;
      };
      my $deadline = Time::HiRes::time() + 2;
      until (-e $ARGV[1]) {
        die "descendant not ready" if Time::HiRes::time() > $deadline;
        Time::HiRes::sleep(0.01);
      }
    }
    Time::HiRes::sleep($target->{addr} eq 'c' ? 9 : $target->{addr} eq 'd' ? 3.2 : 0.01);
    return 0.001;
  }
}
my $probe = bless { properties => { forks => 2, timeout => 1 }, rounds_count => 0 }, 'Fixture';
$probe->ping;
die "wrong result set" unless keys(%{$probe->{rtts}}) == 3 &&
  exists $probe->{rtts}{a} && exists $probe->{rtts}{b} && exists $probe->{rtts}{d} &&
  !exists $probe->{rtts}{c};
`
	output, err := exec.Command(perl, "-I../../SmokePing/lib", "-e", script, logfile, readyfile).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl basefork deadline fixture: %v: %s", err, output)
	}
	events, err := os.ReadFile(logfile)
	if err != nil {
		t.Fatal(err)
	}
	text := string(events)
	if !strings.Contains(text, "timeout c: timeout (5 s) reached") ||
		!strings.Contains(text, "descendant terminated\n") ||
		!strings.Contains(text, "descendant reaped\n") ||
		strings.Index(text, "timeout c:") > strings.Index(text, "start b\n") {
		t.Fatalf("unexpected Perl batch deadline events: %q", text)
	}
}
