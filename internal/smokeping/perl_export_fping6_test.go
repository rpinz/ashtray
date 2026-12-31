package smokeping

import (
	"context"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPerlExportFPing6RealSender(t *testing.T) {
	for _, tc := range []struct{ name, protocol, want string }{
		{"default", "", "6"},
		{"override", "4", "4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testPerlExportFPingRealSender(t, "FPing6", "::1", tc.protocol, tc.want, "", true, "", true)
		})
	}
}

func TestPerlExportFPingSourceRealSender(t *testing.T) {
	for _, tc := range []struct {
		name, probe, host, source string
		supportsSource            bool
	}{
		{"FPing", "FPing", "127.0.0.1", "127.0.0.2", true},
		{"FPing6", "FPing6", "::1", "::2", true},
		{"unsupported-option", "FPing", "127.0.0.1", "127.0.0.2", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testPerlExportFPingRealSender(t, tc.probe, tc.host, "", "", tc.source, tc.supportsSource, "", true)
		})
	}
}

func TestPerlExportFPingTOSRealSender(t *testing.T) {
	for _, tc := range []struct {
		name, probe, host, tos string
		supportsTOS            bool
	}{
		{"ipv4-hex", "FPing", "127.0.0.1", "0x20", true},
		{"ipv6-decimal", "FPing6", "::1", "255", true},
		{"zero", "FPing", "127.0.0.1", "0", true},
		{"hex-zero", "FPing", "127.0.0.1", "0x0", true},
		{"unsupported-option", "FPing", "127.0.0.1", "32", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testPerlExportFPingRealSender(t, tc.probe, tc.host, "", "", "", true, tc.tos, tc.supportsTOS)
		})
	}
}

func testPerlExportFPingRealSender(t *testing.T, probeName, host, protocol, wantProtocol, source string, supportsSource bool, tos string, supportsTOS bool) {
	t.Helper()
	perl := configWireSenderPerl(t)
	dir := t.TempDir()
	binary, trace := filepath.Join(dir, "fping6"), filepath.Join(dir, "trace")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$FPING6_TRACE"
case "$1" in
  -v) echo 'fping: Version 5.0';;
  -h) echo "$FPING_FIXTURE_HELP";;
  *) echo "$FPING_FIXTURE_HOST : 1.0 2.0 3.0";;
esac
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FPING6_TRACE", trace)
	t.Setenv("FPING_FIXTURE_HOST", host)
	help := " -k "
	if supportsSource {
		help += " -S "
	}
	if supportsTOS {
		help += " -O "
	}
	t.Setenv("FPING_FIXTURE_HELP", help)
	if probeName == "FPing6" && wantProtocol == "" {
		wantProtocol = "6"
	}
	cfg := perlExportFixture()
	cfg.PerlExport.DataDir, cfg.PerlExport.Binary = dir, binary
	probe := cfg.ProbeConfigs["site/router"]
	probe.Probe, probe.Host, probe.Protocol, probe.SourceAddress, probe.TOS, probe.UseStdout = probeName, host, protocol, source, tos, true
	master, err := NewMaster(cfg)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(master)
	defer server.Close()
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PERL_LWP_SSL_CA_FILE", ca)
	t.Setenv("SSL_CERT_FILE", ca)
	const sender = `
use strict; use warnings;
use Smokeping;
use Smokeping::Slave;
my ($url, $dir, $binary, $name, $host, $protocol, $source, $tos) = @ARGV;
my $sc = {cache_dir=>$dir, pid_dir=>$dir, master_url=>$url, slave_name=>'agent1', shared_secret=>'secret'};
my $new = Smokeping::Slave::submit_results($sc, {});
die "missing probe config" unless ref($new) eq 'HASH' && exists $new->{Probes}{$name};
my $probes = Smokeping::load_probes($new);
my $p = $probes->{$name};
die "bad probe settings" unless $p->binary eq $binary && $p->pings == 3 && $p->step == 60 &&
 ($p->{properties}{protocol} // '') eq $protocol && ($p->{properties}{sourceaddress} // '') eq $source &&
 ($p->{properties}{tos} // '') eq $tos;
Smokeping::add_targets($new, $probes, $new->{Targets}, $dir);
die "wrong target" unless @{$p->addresses} == 1 && $p->addresses->[0] eq $host;
$p->ping;
my @keys = keys %{$p->{rtts}};
die "missing measurement" unless @keys == 1 && @{$p->{rtts}{$keys[0]}} == 3;
`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, perl, "-I", senderOracleLib(t), "-e", sender, server.URL+"/smokeping", dir, binary, probeName, host, wantProtocol, source, tos)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Perl sender: %v: %s", err, output)
	}
	data, err := os.ReadFile(trace)
	if err != nil || !strings.Contains(string(data), host) ||
		(wantProtocol != "" && !strings.Contains(string(data), "-"+wantProtocol)) ||
		(source != "" && strings.Contains(string(data), "-S"+source) != supportsSource) ||
		(tos != "" && strings.Contains(string(data), "-O"+tos) != (supportsTOS && tos != "0")) {
		t.Fatalf("probe arguments missing from trace %q: %v", data, err)
	}
}
