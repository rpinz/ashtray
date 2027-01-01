package smokeping

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDynamicZeroRepliesAgainstBundledPerl(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	dir := t.TempDir()
	address := filepath.Join(dir, "target.adr")
	if err := os.WriteFile(address, []byte("192.0.2.1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	script := `BEGIN { $INC{"Smokeping.pm"} = 1; package Smokeping; }
require Smokeping::probes::base;
{ package TestProbe; our @ISA = ("Smokeping::probes::base"); sub _pings { 3 } }
my $tree = {};
my $probe = bless { rtts => { $tree => [] }, targets => { $tree => $ARGV[0] },
                    cfg => { General => {} } }, "TestProbe";
print $probe->rrdupdate_string($tree);`
	cmd := exec.Command(perl, "-I", "../../SmokePing/lib", "-e", script, strings.TrimSuffix(address, ".adr"))
	output, err := cmd.CombinedOutput()
	if err != nil || string(output) != "U:3:U:U:U:U" {
		t.Fatalf("Perl zero-reply result %q: %v", output, err)
	}
	if _, err := os.Stat(address); err != nil {
		t.Fatalf("Perl removed dynamic address: %v", err)
	}
}
