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

func TestAnotherCurlAgainstPerl(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	dir := t.TempDir()
	command := filepath.Join(dir, "curl")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'Total: 0.500000 DNS: 0.100000 Redirect: 0.050000 Connect: 0.200000 Appconnect: 0.250000 Pretransfert: 0.300000 Starttransfert: 0.400000\\n'\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	const script = `
use strict;
use warnings;
my ($source, $command, $field, $redirect) = @ARGV;
open my $fh, '<', $source or die $!;
my $text = do { local $/; <$fh> };
my ($method) = $text =~ /(sub pingone \{.*?\n\})\n\n1;/s or die "missing pingone";
{ package Oracle;
  sub make_commandline { return $command; }
  sub pings { return 1; }
  sub do_debug {}
  sub do_log {}
  sub rounds_count { return 1; }
}
eval "package Oracle; $method"; die $@ if $@;
my $obj = bless {}, 'Oracle';
my @times = $obj->pingone({addr=>'host', vars=>{write_out=>$field, include_redirects=>$redirect}});
print @times ? $times[0] : 'U';
`
	for _, field := range []string{"", "time_total", "time_namelookup", "time_redirect", "time_connect", "time_appconnect", "time_pretransfer", "time_starttransfer"} {
		for _, include := range []bool{false, true} {
			yn := "no"
			if include {
				yn = "yes"
			}
			cmd := exec.Command(perl, "-e", script, "../../SmokePing/lib/Smokeping/probes/AnotherCurl.pm", command, field, yn)
			result, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			expected, err := strconv.ParseFloat(strings.TrimSpace(string(result)), 64)
			if err != nil {
				t.Fatalf("Perl output %q: %v", result, err)
			}
			p := CurlProbe{Name: "test", Command: command, Host: "host", Count: 1, Interval: time.Second,
				Options: CurlOptions{URLFormat: "http://%host%/", Timeout: 10, Another: true, WriteOut: field, IncludeRedirects: include}}
			msg, err := p.Once(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			got := msg.Data[0]["median"].(float64) / 1000
			if fmt.Sprintf("%.6f", got) != fmt.Sprintf("%.6f", expected) {
				t.Errorf("field %s redirects %v: Go %v Perl %v", field, include, got, expected)
			}
		}
	}
}

func TestAnotherCurlConfig(t *testing.T) {
	config := `*** General ***
datadir = /tmp/data
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ AnotherCurl
*** Targets ***
probe = AnotherCurl
urlformat = http://%host%/
write_out = time_connect
+ site
host = localhost
`
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Probes["AnotherCurl"].Binary != "/usr/bin/curl" || !cfg.Targets[0].Curl.Another || cfg.Targets[0].Curl.WriteOut != "time_connect" {
		t.Fatalf("unexpected AnotherCurl config: %+v", cfg.Targets[0])
	}
	for _, setting := range []string{"write_out = invalid", "expect = body", "require_zero_status = yes"} {
		_, err := Parse(strings.NewReader(strings.Replace(config, "write_out = time_connect", setting, 1)))
		if err == nil {
			t.Errorf("accepted %q", setting)
		}
	}
}
