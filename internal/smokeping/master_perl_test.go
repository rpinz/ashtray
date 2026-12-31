package smokeping

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
)

func TestMasterWithPerlSender(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	env := os.Environ()
	if lib := os.Getenv("PERL_HMAC_LIB"); lib != "" {
		env = append(env, "PERL5LIB="+lib)
	}
	check := exec.Command(perl, "-MDigest::HMAC_MD5", "-MLWP::UserAgent", "-e", "1")
	check.Env = env
	if out, err := check.CombinedOutput(); err != nil {
		if os.Getenv("PERL_HMAC_LIB") != "" {
			t.Fatalf("Perl sender dependencies unavailable: %v: %s", err, out)
		}
		t.Skip("Perl sender dependencies unavailable")
	}
	dir := t.TempDir()
	path, secret := filepath.Join(dir, "router~agent1.rrd"), filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{BaseDir: dir, Command: command, Filename: path,
		Step: 10, Pings: 3, Archives: []string{"RRA:AVERAGE:0.5:1:100"}, CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	master, err := NewMaster(MasterConfig{SlaveName: "agent1", SecretFile: secret, AllowProtocol2HTTP: true,
		Targets: map[string]*rrd.SmokeOutput{"site/router": store}, Pings: map[string]int{"site/router": 3}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(master)
	defer server.Close()
	const oracle = `
use strict;
use warnings;
use Digest::HMAC_MD5 qw(hmac_md5_hex);
use LWP::UserAgent;
use Storable qw(nstore retrieve);
use Safe;
my ($source, $url, $dir, $timestamp) = @ARGV;
open my $fh, '<', $source or die $!;
my $text = do { local $/; <$fh> };
my ($method) = $text =~ /(sub submit_results \{.*?\n\})\n\n1;/s or die "missing submit_results";
our $PROTOCOL = "2";
our $entry = "/site/router\t$timestamp\tU:1:0.02:0.01:0.02:U";
sub get_results { return [$entry] }
{ package Smokeping; sub do_debuglog {} }
eval $method; die $@ if $@;
submit_results({cache_dir=>$dir, master_url=>$url, slave_name=>'agent1', shared_secret=>'secret'}, {__last=>1}, undef, {});
die "sender retained cache" if -e "$dir/data.cache";
`
	ts := time.Now().Unix()
	cmd := exec.Command(perl, "-e", oracle, "../../SmokePing/lib/Smokeping/Slave.pm", server.URL+"/smokeping", dir, fmt.Sprint(ts))
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Perl sender: %v: %s", err, out)
	}
	raw, err := exec.Command(command, "lastupdate", path).CombinedOutput()
	if err != nil || !strings.Contains(string(raw), "U 1 0.02 0.01 0.02 U") {
		t.Fatalf("Perl sender RRD: %s (%v); Perl output %s", raw, err, out)
	}
}
