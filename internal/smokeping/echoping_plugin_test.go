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

func TestEchoPingPlugins(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "args")
	t.Setenv("ECHO_ARGS_FILE", path)
	binary := filepath.Join(dir, "echoping")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$ECHO_ARGS_FILE\"\nprintf 'Elapsed time: 0.1 seconds\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	const template = `*** General ***
datadir = /tmp/data
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ PROBE
*** Targets ***
probe = PROBE
OPTIONS
+ site
host = localhost
`
	const oracle = `
use strict;
use warnings;
my ($base, $derived, $plugin) = @ARGV;
sub method {
  my ($file, $name) = @_;
  open my $fh, '<', $file or die $!;
  my $text = do { local $/; <$fh> };
  my ($m) = $text =~ /(sub $name \{.*?\n\})\n\n/s or die "missing $name";
  return $m;
}
my $m = method($base, 'proto_args');
eval "package Oracle; $m"; die $@ if $@;
if ($derived ne $base) {
  $m = method($derived, 'plugin_args');
  eval "package Oracle; $m"; die $@ if $@;
}
my $obj = bless {}, 'Oracle';
my $target = {vars=>{plugin=>$plugin, dns_type=>'AAAA', dns_tcp=>'yes',
 dns_request=>'example.org', ldap_request=>'(objectclass=*)',
 ldap_base=>'dc=example,dc=org', ldap_scope=>'sub', whois_request=>'example.org'}};
my @args = ($obj->proto_args($target), '-n', '1', 'localhost');
push @args, $obj->plugin_args($target) if $derived ne $base;
print join("\n", @args);
`
	cases := []struct {
		mode, options string
		args          []string
	}{
		{"EchoPingPlugin", "plugin = random", []string{"-m", "random", "-n", "1", "localhost"}},
		{"EchoPingDNS", "dns_request = example.org\ndns_type = AAAA\ndns_tcp = yes", []string{"-m", "dns", "-n", "1", "localhost", "-t", "AAAA", "--tcp", "example.org"}},
		{"EchoPingLDAP", "ldap_request = (objectclass=*)\nldap_base = dc=example,dc=org\nldap_scope = sub", []string{"-m", "ldap", "-n", "1", "localhost", "-r", "(objectclass=*)", "-b", "dc=example,dc=org", "-s", "sub"}},
		{"EchoPingWhois", "whois_request = example.org", []string{"-m", "whois", "-n", "1", "localhost", "example.org"}},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			input := strings.ReplaceAll(strings.Replace(template, "OPTIONS", tc.options, 1), "PROBE", tc.mode)
			cfg, err := Parse(strings.NewReader(input))
			if err != nil {
				t.Fatal(err)
			}
			opts := cfg.Targets[0].EchoPing
			p := EchoPingProbe{Name: "probe", Command: binary, Host: "localhost", Count: 1, Interval: time.Second, Options: opts}
			if _, err := p.Once(context.Background()); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			want := append([]string{"-t", "5"}, tc.args...)
			if got := strings.Split(strings.TrimSpace(string(raw)), "\n"); !reflect.DeepEqual(got, want) {
				t.Fatalf("arguments: %q, want %q", got, want)
			}
			if perl, err := exec.LookPath("perl"); err == nil && smokePingAvailable(t) {
				base := "../../SmokePing/lib/Smokeping/probes/EchoPingPlugin.pm"
				derived := "../../SmokePing/lib/Smokeping/probes/" + tc.mode + ".pm"
				result, err := exec.Command(perl, "-e", oracle, base, derived, opts.Plugin).CombinedOutput()
				if err != nil {
					t.Fatalf("Perl oracle: %s (%v)", result, err)
				}
				var perlArgs []string
				for _, item := range strings.Split(string(result), "\n") {
					perlArgs = append(perlArgs, strings.Fields(item)...)
				}
				if !reflect.DeepEqual(perlArgs, tc.args) {
					t.Fatalf("Perl arguments: %q, want %q", perlArgs, tc.args)
				}
			}
			for _, invalid := range []string{"udp = no", "fill = x", "size = 10", "pluginargs = -x"} {
				if _, err := Parse(strings.NewReader(strings.Replace(input, "+ site", invalid+"\n+ site", 1))); err == nil {
					t.Errorf("accepted %q for %s", invalid, tc.mode)
				}
			}
			if tc.mode != "EchoPingLDAP" {
				if _, err := Parse(strings.NewReader(strings.Replace(input, tc.options, "", 1))); err == nil {
					t.Error("accepted missing mandatory plugin setting")
				}
			}
			if tc.mode == "EchoPingDNS" {
				defaultInput := strings.Replace(input, "dns_type = AAAA\ndns_tcp = yes\n", "", 1)
				defaultCfg, err := Parse(strings.NewReader(defaultInput))
				if err != nil || defaultCfg.Targets[0].EchoPing.DNSType != "A" || defaultCfg.Targets[0].EchoPing.DNSTCP {
					t.Fatalf("wrong DNS defaults: %+v %v", defaultCfg.Targets, err)
				}
				if _, err := Parse(strings.NewReader(strings.Replace(input, "dns_request = example.org", "dns_request = -x", 1))); err == nil {
					t.Error("accepted option-like DNS request")
				}
			}
			if tc.mode == "EchoPingLDAP" {
				p.Options.LDAPRequest, p.Options.LDAPBase, p.Options.LDAPScope = "0", "0", "0"
				if _, err := p.Once(context.Background()); err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(path)
				if err != nil || strings.Contains(string(raw), "\n-r\n") || strings.Contains(string(raw), "\n-b\n") || strings.Contains(string(raw), "\n-s\n") {
					t.Fatalf("Perl-false LDAP values produced options: %q %v", raw, err)
				}
			}
		})
	}
}
