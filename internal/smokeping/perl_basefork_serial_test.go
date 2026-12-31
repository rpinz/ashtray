package smokeping

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPerlBaseforkSerialProbes(t *testing.T) {
	perl := perlBaseforkFixture(t)
	logfile := filepath.Join(t.TempDir(), "events")
	const script = `
use strict; use warnings;
use Smokeping::probes::basefork;
use Time::HiRes qw(sleep);
{ package Fixture;
  our @ISA = ('Smokeping::probes::basefork');
  sub targets {
    my $self = shift;
    return [map { { addr => $self->{name} . $_, tree => $_, vars => { timeout => 1 } } } qw(1 2)];
  }
  sub pings { return 1 }
  sub do_debug {}
  sub pingone {
    my ($self, $target) = @_;
    open my $start, '>>', $ARGV[0] or die $!;
    print $start "start $target->{addr}\n"; close $start;
    Time::HiRes::sleep(0.1);
    open my $end, '>>', $ARGV[0] or die $!;
    print $end "end $target->{addr}\n"; close $end;
    return 0.001;
  }
}
my %probes = map { $_ => bless { name => $_, properties => { forks => 2, timeout => 1 },
  rounds_count => 0 }, 'Fixture' } qw(A B);
Smokeping::run_probes(\%probes, undef);
die "missing results" unless keys(%{$probes{A}{rtts}}) == 2 && keys(%{$probes{B}{rtts}}) == 2;
`
	output, err := exec.Command(perl, "-I../../SmokePing/lib", "-e", script, logfile).CombinedOutput()
	if err != nil {
		t.Fatalf("Perl serial basefork fixture: %v: %s", err, output)
	}
	events, err := os.ReadFile(logfile)
	if err != nil {
		t.Fatal(err)
	}
	text := string(events)
	for _, line := range []string{"start A1\n", "start A2\n", "end A1\n", "end A2\n", "start B1\n", "start B2\n", "end B1\n", "end B2\n"} {
		if strings.Count(text, line) != 1 {
			t.Fatalf("unexpected serial events: %q", text)
		}
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != 8 {
		t.Fatalf("unexpected serial events: %q", text)
	}
	first := lines[0][len(lines[0])-2]
	for i, line := range lines {
		family := line[len(line)-2]
		if (i < 4) != (family == first) {
			t.Fatalf("probe families overlapped: %q", text)
		}
	}
}
