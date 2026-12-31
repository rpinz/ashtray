package app

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestPerlParsedForkBootstrap(t *testing.T) {
	if os.Getenv("PERL_CGI_LIB") == "" {
		t.Skip("set retained Perl/RRD fixture paths for the basefork oracle")
	}
	if _, err := exec.LookPath("perl"); err != nil {
		t.Skip("Perl unavailable")
	}
	if runtime.GOOS != "linux" {
		t.Skip("Perl fork scheduling requires Linux")
	}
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
			binary := ""
			if family == "SSH" || family == "TCPPing" || family == "TraceroutePing" || family == "Curl" || family == "AnotherCurl" || family == "Qstat" || family == "SipSak" || family == "IRTT" || strings.HasPrefix(family, "EchoPing") {
				binary = "binary = /bin/true\n"
				probe += "\n" + binary
			}
			if family == "WebProxyFilter" {
				binary = "deny_re = LOCAL\n"
				probe += "\ndeny_re = BLOCKED"
			}
			if family == "SendEmail" {
				binary = "from = local@example.test\nto = local@example.test\n"
				probe += "\nfrom = sender@example.test\nto = recipient@example.test"
			}
			targetProbe := "probe = " + family
			if family == "TraceroutePing" {
				targetProbe += "\ndesthost = 127.0.0.1"
			}
			if family == "Curl" || family == "AnotherCurl" {
				targetProbe += "\nurlformat = http://remote.invalid/%host%/\ntimeout = 17"
			}
			urlEcho := family == "EchoPingHttp" || family == "EchoPingHttps" || family == "EchoPingIcp"
			localEcho := urlEcho || family == "EchoPingPlugin" || family == "EchoPingDNS" || family == "EchoPingLDAP" || family == "EchoPingWhois"
			if urlEcho {
				targetProbe += "\nurl = http://remote.invalid/remote\ntimeout = 17"
			}
			switch family {
			case "EchoPingPlugin":
				targetProbe += "\nplugin = remote"
			case "EchoPingDNS":
				targetProbe += "\ndns_request = remote.invalid"
			case "EchoPingWhois":
				targetProbe += "\nwhois_request = remote.invalid"
			}
			source := strings.NewReplacer("@prefix@", dir, "@SENDMAIL@", "/bin/true", "james.address", "127.0.0.1",
				"+ FPing\n\nbinary = /usr/sbin/fping", probe,
				"probe = FPing", targetProbe).Replace(string(example))
			path := filepath.Join(dir, "perl-config")
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			const script = `use strict; use warnings; use Smokeping;
my $cfg = Smokeping::get_config(Smokeping::get_parser(), $ARGV[0]);
$cfg->{__last}=100;
print Smokeping::Master::extract_config($cfg, "boomer");`
			wire, err := exec.Command("perl", "-I../../SmokePing/lib", "-e", script, path).CombinedOutput()
			if err != nil {
				t.Fatalf("Perl parser/extractor: %v: %s", err, wire)
			}
			remote, err := smokeping.DecodePerlSenderConfig(string(wire))
			if err != nil {
				t.Fatal(err)
			}
			localTarget := ""
			targetPath := "+ local\n"
			if family == "TraceroutePing" {
				localTarget = "desthost = 127.0.0.1\n"
			}
			if family == "Curl" || family == "AnotherCurl" || localEcho {
				targetPath = ""
				for depth, component := range strings.Split(remote.Assignments[0].Path, "/") {
					targetPath += strings.Repeat("+", depth+1) + " " + component + "\n"
				}
				if urlEcho {
					localTarget = "url = http://local.invalid/local\ntimeout = 7\n"
				} else if localEcho {
					localTarget = "timeout = 7\n"
					switch family {
					case "EchoPingPlugin":
						localTarget += "plugin = local\n"
					case "EchoPingDNS":
						localTarget += "dns_request = local.invalid\n"
					case "EchoPingWhois":
						localTarget += "whois_request = local.invalid\n"
					}
				} else {
					localTarget = "urlformat = http://local.invalid/%host%/\ntimeout = 7\n"
				}
			}
			local := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 300
pings = 20
AVERAGE 0.5 1 100
*** Probes ***
+ %s
%s
*** Targets ***
probe = %s
%s
host = 127.0.0.1
%s
`, filepath.Join(dir, "data"), family, binary, family, targetPath, localTarget)
			localPath := filepath.Join(dir, "local-config")
			if err := os.WriteFile(localPath, []byte(local), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadSmokePingPerlSenderConfiguration(dir, localPath, "boomer", remote)
			if err != nil || len(cfg.perlForkBatches) != 1 || cfg.perlForkBatches[0].family != family {
				t.Fatalf("parsed %s bootstrap: %v", family, err)
			}
			if family == "Qstat" && (len(cfg.SmokeQstatProbes) != 1 || cfg.SmokeQstatProbes[0].Command != "/bin/true" ||
				cfg.SmokeQstatProbes[0].Options.Game != "q3s" || cfg.SmokeQstatProbes[0].Options.Timeout != "5") {
				t.Fatalf("parsed Qstat defaults were not retained: %+v", cfg.SmokeQstatProbes)
			}
			if family == "SipSak" && (len(cfg.SmokeSipSakProbes) != 1 || cfg.SmokeSipSakProbes[0].Command != "/bin/true" ||
				cfg.SmokeSipSakProbes[0].Options.Timeout != 2*time.Second) {
				t.Fatalf("parsed SipSak defaults were not retained: %+v", cfg.SmokeSipSakProbes)
			}
			if family == "IRTT" && (len(cfg.SmokeIRTTProbes) != 1 || cfg.SmokeIRTTProbes[0].Command != "/bin/true" ||
				cfg.SmokeIRTTProbes[0].Options.Metric != "rtt" || cfg.SmokeIRTTProbes[0].Options.SampleInterval != time.Second) {
				t.Fatalf("parsed IRTT defaults were not retained: %+v", cfg.SmokeIRTTProbes)
			}
			if strings.HasPrefix(family, "EchoPing") && !localEcho && (len(cfg.SmokeEchoPingProbes) != 1 ||
				cfg.SmokeEchoPingProbes[0].Command != "/bin/true" || cfg.SmokeEchoPingProbes[0].Options.Timeout != "5") {
				t.Fatalf("parsed EchoPing defaults were not retained: %+v", cfg.SmokeEchoPingProbes)
			}
			if localEcho && (len(cfg.SmokeEchoPingProbes) != 1 ||
				cfg.SmokeEchoPingProbes[0].Command != "/bin/true" ||
				cfg.SmokeEchoPingProbes[0].Options.Timeout != "7" ||
				cfg.perlForkBatches[0].targets[0].timeout != 7*time.Second) {
				t.Fatalf("sender-local EchoPing settings were not retained: %+v %+v", cfg.SmokeEchoPingProbes, cfg.perlForkBatches)
			}
			if urlEcho && cfg.SmokeEchoPingProbes[0].Options.URL != "http://local.invalid/local" {
				t.Fatal("sender-local EchoPing URL was not retained")
			}
			if family == "WebProxyFilter" && (len(cfg.SmokeWebProxyFilterProbes) != 1 ||
				cfg.SmokeWebProxyFilterProbes[0].Options.DenyREText != "BLOCKED" ||
				cfg.SmokeWebProxyFilterProbes[0].Options.Timeout != 2*time.Second) {
				t.Fatalf("parsed WebProxyFilter defaults were not retained: %+v", cfg.SmokeWebProxyFilterProbes)
			}
			if family == "SendEmail" && (len(cfg.SmokeSendEmailProbes) != 1 ||
				cfg.SmokeSendEmailProbes[0].Options.From != "sender@example.test" ||
				cfg.SmokeSendEmailProbes[0].Options.To != "recipient@example.test" ||
				cfg.SmokeSendEmailProbes[0].Port != 25) {
				t.Fatalf("parsed SendEmail defaults were not retained: %+v", cfg.SmokeSendEmailProbes)
			}
			if family == "Curl" || family == "AnotherCurl" {
				if len(cfg.SmokeCurlProbes) != 1 || cfg.SmokeCurlProbes[0].Options.URLFormat != "http://local.invalid/%host%/" ||
					cfg.SmokeCurlProbes[0].Options.Timeout != 7 || cfg.perlForkBatches[0].targets[0].timeout != 7*time.Second {
					t.Fatalf("sender-local Curl settings were not retained: %+v %+v", cfg.SmokeCurlProbes, cfg.perlForkBatches)
				}
				remote.ForkControls[family] = smokeping.PerlForkControl{Forks: 5, TimeoutSeconds: 1}
				if _, err := LoadSmokePingPerlSenderConfiguration(dir, localPath, "boomer", remote); err == nil {
					t.Fatal("accepted receiver-controlled Curl fork timeout")
				}
				remote.ForkControls[family] = smokeping.PerlForkControl{Forks: 5}
				if err := os.WriteFile(localPath, []byte(strings.Replace(local, "timeout = 7", "timeout = 0", 1)), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := LoadSmokePingPerlSenderConfiguration(dir, localPath, "boomer", remote); err == nil {
					t.Fatal("accepted unlimited sender-local timeout in a Perl fork batch")
				}
			}
		})
	}
}
