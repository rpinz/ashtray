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

func TestEchoPingHTTPVariants(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "args")
	t.Setenv("ECHO_ARGS_FILE", path)
	binary := filepath.Join(dir, "echoping")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$ECHO_ARGS_FILE\"\nprintf 'Elapsed time: 0.1 seconds\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := `*** General ***
datadir = /tmp/data
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ PROBE
*** Targets ***
probe = PROBE
port = 8080
url = /status
ignore_cache = yes
revalidate_data = yes
accept_redirects = yes
+ site
host = localhost
`
	const oracle = `
use strict;
use warnings;
my ($http, $https, $mode) = @ARGV;
sub method {
  open my $fh, '<', shift or die $!;
  my $text = do { local $/; <$fh> };
  my ($m) = $text =~ /(sub proto_args \{.*?\n\})\n\nsub ProbeDesc/s or die "missing proto_args";
  return $m;
}
my $m = method($http);
eval "package OracleHTTP; $m"; die $@ if $@;
{ package OracleHTTPS; our @ISA = ('OracleHTTP'); }
$m = method($https);
eval "package OracleHTTPS; $m"; die $@ if $@;
my $class = $mode eq 'EchoPingHttps' ? 'OracleHTTPS' : 'OracleHTTP';
my $obj = bless {}, $class;
print join("\n", $obj->proto_args({vars=>{
 url=>'/status', ignore_cache=>'yes', revalidate_data=>'yes', accept_redirects=>'yes'
}}));
`
	for _, mode := range []string{"EchoPingHttp", "EchoPingHttps"} {
		t.Run(mode, func(t *testing.T) {
			input := strings.ReplaceAll(config, "PROBE", mode)
			cfg, err := Parse(strings.NewReader(input))
			if err != nil {
				t.Fatal(err)
			}
			opts := cfg.Targets[0].EchoPing
			if opts.Timeout != "10" || opts.URL != "/status" || opts.Port != "8080" {
				t.Fatalf("wrong HTTP options: %+v", opts)
			}
			defaults := strings.NewReplacer("port = 8080\n", "", "url = /status\n", "", "ignore_cache = yes\n", "", "revalidate_data = yes\n", "", "accept_redirects = yes\n", "").Replace(input)
			defaultCfg, err := Parse(strings.NewReader(defaults))
			if err != nil {
				t.Fatal(err)
			}
			defaultOpts := defaultCfg.Targets[0].EchoPing
			if defaultOpts.Timeout != "10" || defaultOpts.URL != "/" || defaultOpts.Port != "" ||
				defaultOpts.IgnoreCache || defaultOpts.RevalidateData || defaultOpts.AcceptRedirects {
				t.Fatalf("wrong defaults: %+v", defaultOpts)
			}
			override := strings.Replace(input, "host = localhost", "host = localhost\nurl = /child\nignore_cache = no", 1)
			childCfg, err := Parse(strings.NewReader(override))
			if err != nil {
				t.Fatal(err)
			}
			if childCfg.Targets[0].EchoPing.URL != "/child" || childCfg.Targets[0].EchoPing.IgnoreCache {
				t.Fatalf("wrong inherited options: %+v", childCfg.Targets[0].EchoPing)
			}
			p := EchoPingProbe{Name: "http", Command: binary, Host: "localhost", Count: 1, Interval: time.Second, Options: opts}
			if _, err := p.Once(context.Background()); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(strings.TrimSpace(string(raw)), "\n")
			want := []string{"-t", "10"}
			proto := []string{"-h", "/status", "-A", "-a", "-R"}
			if mode == "EchoPingHttps" {
				proto = append([]string{"-C"}, proto...)
			}
			want = append(want, proto...)
			want = append(want, "-n", "1", "localhost:8080")
			if !reflect.DeepEqual(args, want) {
				t.Fatalf("arguments: %q, want %q", args, want)
			}
			if perl, err := exec.LookPath("perl"); err == nil && smokePingAvailable(t) {
				cmd := exec.Command(perl, "-e", oracle, "../../SmokePing/lib/Smokeping/probes/EchoPingHttp.pm", "../../SmokePing/lib/Smokeping/probes/EchoPingHttps.pm", mode)
				result, err := cmd.CombinedOutput()
				if err != nil || !reflect.DeepEqual(strings.Split(string(result), "\n"), proto) {
					t.Fatalf("Perl protocol flags: %q %v", result, err)
				}
			}
			for _, invalid := range []string{"udp = no", "fill = x", "size = 10"} {
				if _, err := Parse(strings.NewReader(strings.Replace(input, "+ site", invalid+"\n+ site", 1))); err == nil {
					t.Errorf("accepted %q for %s", invalid, mode)
				}
			}
		})
	}
}
