package smokeping

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPerlParsedForkFamilyDefaults(t *testing.T) {
	perl := perlBaseforkFixture(t)
	example, err := os.ReadFile("../../SmokePing/etc/config.dist.in")
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range []string{"AnotherDNS", "AnotherSSH", "SSH", "TCPPing", "TraceroutePing", "Curl", "AnotherCurl", "Qstat", "SipSak", "IRTT", "EchoPing", "EchoPingChargen", "EchoPingDiscard", "EchoPingSmtp", "EchoPingHttp", "EchoPingHttps", "EchoPingIcp", "EchoPingPlugin", "EchoPingDNS", "EchoPingLDAP", "EchoPingWhois", "WebProxyFilter", "SendEmail"} {
		t.Run(family, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"cache", "data", "var", "etc"} {
				if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"smokemail.dist", "tmail.dist", "basepage.html.dist", "smokeping_secrets.dist"} {
				data, err := os.ReadFile(filepath.Join("../../SmokePing/etc", name))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "etc", name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			probe := "+ " + family
			if family == "SSH" || family == "TCPPing" || family == "TraceroutePing" || family == "Curl" || family == "AnotherCurl" || family == "Qstat" || family == "SipSak" || family == "IRTT" || strings.HasPrefix(family, "EchoPing") {
				probe += "\nbinary = /bin/true"
			}
			if family == "WebProxyFilter" {
				probe += "\ndeny_re = BLOCKED"
			}
			if family == "SendEmail" {
				probe += "\nfrom = sender@example.test\nto = recipient@example.test"
			}
			targetProbe := "probe = " + family
			if family == "TraceroutePing" {
				targetProbe += "\ndesthost = 127.0.0.1"
			}
			if family == "Curl" || family == "AnotherCurl" {
				targetProbe += "\nurlformat = http://%host%/"
			}
			if family == "EchoPingIcp" {
				targetProbe += "\nurl = http://example.test/"
			}
			switch family {
			case "EchoPingPlugin":
				targetProbe += "\nplugin = random"
			case "EchoPingDNS":
				targetProbe += "\ndns_request = example.test"
			case "EchoPingWhois":
				targetProbe += "\nwhois_request = example.test"
			}
			config := strings.NewReplacer("@prefix@", dir, "@SENDMAIL@", "/bin/true", "james.address", "127.0.0.1",
				"+ FPing\n\nbinary = /usr/sbin/fping", probe,
				"probe = FPing", targetProbe).Replace(string(example))
			path := filepath.Join(dir, "config")
			if err := os.WriteFile(path, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			const script = `
use strict; use warnings; use Smokeping; use Safe; use JSON::PP;
my $cfg = Smokeping::get_config(Smokeping::get_parser(), $ARGV[0]);
$cfg->{__last}=100;
my $serialized=Smokeping::Master::extract_config($cfg, "boomer");
my $value=Safe->new->reval($serialized);
die "invalid extracted config: $@" if $@;
print encode_json({serialized=>$serialized, probe=>$value->{Probes}{$ARGV[1]},
                   target=>$value->{Targets}{Test}{James}});
`
			output, err := exec.Command(perl, "-I../../SmokePing/lib", "-e", script, path, family).CombinedOutput()
			if err != nil {
				t.Fatalf("Perl parsed %s fixture: %v: %s", family, err, output)
			}
			var result struct {
				Serialized string
				Probe      map[string]any
				Target     map[string]any
			}
			if err := json.Unmarshal(output, &result); err != nil {
				t.Fatal(err)
			}
			mapped, err := DecodePerlSenderConfig(result.Serialized)
			expectedTimeout := 5 * time.Second
			if family == "SSH" || family == "TCPPing" || family == "TraceroutePing" || family == "Curl" || family == "AnotherCurl" || family == "Qstat" || family == "SipSak" || family == "IRTT" || family == "SendEmail" || isPerlLocalEchoPing(family) {
				expectedTimeout = 0
			}
			if family == "WebProxyFilter" {
				expectedTimeout = 2 * time.Second
			}
			expectedProbeTimeout := 5
			if family == "Curl" || family == "AnotherCurl" || isPerlLocalEchoPing(family) {
				expectedProbeTimeout = 0
			} else if family == "WebProxyFilter" {
				expectedProbeTimeout = 2
			}
			if err != nil || len(mapped.Assignments) != 1 ||
				mapped.ForkControls[family] != (PerlForkControl{Forks: 5, TimeoutSeconds: expectedProbeTimeout}) ||
				mapped.ForkTargetTimeouts["Test/James"] != expectedTimeout ||
				(family == "SSH" && mapped.SSHInitHost != "127.0.0.1") {
				t.Fatalf("%s parsed mapping: controls=%+v targets=%+v err=%v (probe defaults=%v target=%v)", family, mapped.ForkControls, mapped.ForkTargetTimeouts, err, result.Probe, result.Target)
			}
		})
	}
}
