package smokeping

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCurlProbeAgainstSmokePing(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	dir := t.TempDir()
	command := filepath.Join(dir, "curl")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'ready\\nTime: 0.500000 DNS time: 0.100000 Redirect time: 0.050000\\n'\nexit \"$CURL_STATUS\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	const script = `
use strict;
use warnings;
my ($source, $command, $include, $required, $expect) = @ARGV;
open my $fh, '<', $source or die $!;
my $text = do { local $/; <$fh> };
my ($method) = $text =~ /(sub pingone \{.*?\n\})\n\n1;/s or die "missing Curl pingone";
{
    package CurlOracle;
    sub make_commandline { return $command; }
    sub pings { return 1; }
    sub do_debug {}
    sub do_log {}
    sub rounds_count { return 1; }
}
eval "package CurlOracle; $method";
die $@ if $@;
my $obj = bless {}, 'CurlOracle';
my @times = $obj->pingone({addr=>'host', vars=>{
    expect=>$expect, include_redirects=>$include, require_zero_status=>$required
}});
print @times ? $times[0] : 'U';
`
	for _, status := range []string{"0", "1"} {
		t.Setenv("CURL_STATUS", status)
		for _, include := range []bool{false, true} {
			for _, required := range []bool{false, true} {
				for _, expect := range []string{"ready", "missing"} {
					yn := func(v bool) string {
						if v {
							return "yes"
						}
						return "no"
					}
					cmd := exec.Command(perl, "-e", script, filepath.Join("..", "..", "SmokePing", "lib", "Smokeping", "probes", "Curl.pm"), command, yn(include), yn(required), expect)
					output, err := cmd.Output()
					if err != nil {
						t.Fatalf("Perl oracle: %v", err)
					}
					p := CurlProbe{Name: "test", Command: command, Host: "host", Count: 1, Interval: time.Second,
						Options: CurlOptions{URLFormat: "http://%host%/", Timeout: 10, IncludeRedirects: include, RequireSuccess: required, Expect: expect}}
					msg, err := p.Once(context.Background())
					if err != nil {
						t.Fatal(err)
					}
					got := msg.Data[0]
					if strings.TrimSpace(string(output)) == "U" {
						if got["loss"] != float64(1) {
							t.Errorf("status=%s include=%v required=%v expect=%s: Go=%v Perl=U", status, include, required, expect, got)
						}
						continue
					}
					seconds, err := strconv.ParseFloat(strings.TrimSpace(string(output)), 64)
					if err != nil {
						t.Fatal(err)
					}
					if got["loss"] != float64(0) || fmt.Sprintf("%.6f", got["median"].(float64)/1000) != fmt.Sprintf("%.6f", seconds) {
						t.Errorf("status=%s include=%v required=%v expect=%s: Go=%v Perl=%s", status, include, required, expect, got, output)
					}
				}
			}
		}
	}
}
