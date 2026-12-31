package smokeping

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
)

func perlExportFixture() MasterConfig {
	return MasterConfig{
		SlaveName: "agent1", Secret: []byte("secret"),
		Targets: map[string]*rrd.SmokeOutput{"site/router": {}},
		Pings:   map[string]int{"site/router": 3},
		ProbeConfigs: map[string]*SenderProbeConfig{"site/router": {
			Host: "example.com", Probe: "FPing", Step: 60, MinIntervalMillis: 10,
		}},
		PerlExport: &PerlExportConfig{Generation: 42, DataDir: "/sender/data", Binary: "/sender/bin/fping"},
	}
}

func perlExportRequest(t *testing.T, master *Master, sender, secret, data, configTime string, tls bool, forwarded ...string) *httptest.ResponseRecorder {
	t.Helper()
	mac := hmac.New(md5.New, []byte(secret))
	_, _ = mac.Write([]byte(data))
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, field := range [][2]string{{"slave", sender}, {"key", hex.EncodeToString(mac.Sum(nil))},
		{"protocol", "2"}, {"config_time", configTime}, {"data", data}} {
		if err := writer.WriteField(field[0], field[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	scheme := "http"
	if tls {
		scheme = "https"
	}
	request := httptest.NewRequest(http.MethodPost, scheme+"://example.test/smokeping", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	if len(forwarded) != 0 {
		request.Header.Set("X-Forwarded-Proto", forwarded[0])
	}
	result := httptest.NewRecorder()
	master.ServeHTTP(result, request)
	return result
}

func TestMasterProtocol2TransportPolicy(t *testing.T) {
	cfg := perlExportFixture()
	secure, err := NewMaster(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, forwarded string
		tls             bool
		want            int
	}{
		{"plaintext", "", false, http.StatusForbidden},
		{"spoofed-proxy", "https", false, http.StatusForbidden},
		{"tls", "", true, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := perlExportRequest(t, secure, "agent1", "secret", "", "42", tc.tls, tc.forwarded)
			if got.Code != tc.want {
				t.Fatalf("status %d, want %d: %s", got.Code, tc.want, got.Body.String())
			}
		})
	}
	cfg.AllowProtocol2HTTP = true
	legacy, err := NewMaster(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := perlExportRequest(t, legacy, "agent1", "secret", "", "42", false); got.Code != http.StatusOK {
		t.Fatalf("opted-in HTTP rejected: %d", got.Code)
	}
	if got := perlExportRequest(t, legacy, "agent1", "secret", "", "0", false); got.Code != http.StatusForbidden {
		t.Fatalf("plaintext Perl export accepted: %d", got.Code)
	}
}

func TestPerlExportWire(t *testing.T) {
	cfg := perlExportFixture()
	cfg.AllowProtocol2HTTP = true
	master, err := NewMaster(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, sender, secret, generation string
		tls                              bool
		status                           int
		contentType                      string
	}{
		{"new", "agent1", "secret", "0", true, 200, "application/smokeping-config"},
		{"same", "agent1", "secret", "42", true, 200, "text/plain"},
		{"newer", "agent1", "secret", "43", true, 200, "text/plain"},
		{"same-http", "agent1", "secret", "42", false, 200, "text/plain"},
		{"no-tls", "agent1", "secret", "0", false, 403, "text/plain; charset=utf-8"},
		{"bad-auth", "agent1", "wrong", "0", true, 401, "text/plain; charset=utf-8"},
		{"bad-sender", "agent2", "secret", "0", true, 401, "text/plain; charset=utf-8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := perlExportRequest(t, master, tc.sender, tc.secret, "", tc.generation, tc.tls)
			if response.Code != tc.status || response.Header().Get("Content-Type") != tc.contentType {
				t.Fatalf("status %d headers %v body %s", response.Code, response.Header(), response.Body.String())
			}
			if tc.contentType == "application/smokeping-config" {
				mac := hmac.New(md5.New, cfg.Secret)
				_, _ = mac.Write(response.Body.Bytes())
				if response.Header().Get("Key") != hex.EncodeToString(mac.Sum(nil)) || response.Header().Get("Protocol") != "2" ||
					!strings.Contains(response.Body.String(), "'__last'=>42") || strings.Contains(response.Body.String(), "secret") {
					t.Fatalf("bad signed configuration: %v %s", response.Header(), response.Body.String())
				}
			} else if tc.status == 200 && response.Body.String() != "OK\n" {
				t.Fatalf("bad no-change response: %q", response.Body.String())
			}
		})
	}
	cfg.PerlExport = nil
	off, err := NewMaster(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := perlExportRequest(t, off, "agent1", "secret", "", "0", true); got.Code != 400 {
		t.Fatalf("default off accepted empty poll: %d", got.Code)
	}
	if got := perlQuote("a'\\b"); got != `'a\'\\b'` {
		t.Fatalf("unsafe Perl quoting: %q", got)
	}
}

func TestPerlExportValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*MasterConfig)
	}{
		{"generation", func(c *MasterConfig) { c.PerlExport.Generation = 0 }},
		{"binary-shell", func(c *MasterConfig) { c.PerlExport.Binary = "/bin/fping;id" }},
		{"data-relative", func(c *MasterConfig) { c.PerlExport.DataDir = "../data" }},
		{"data-parent", func(c *MasterConfig) { c.PerlExport.DataDir = "/a/../data" }},
		{"missing-config", func(c *MasterConfig) { c.ProbeConfigs = nil }},
		{"unknown-config", func(c *MasterConfig) { c.ProbeConfigs["other"] = &SenderProbeConfig{} }},
		{"other-probe", func(c *MasterConfig) { c.ProbeConfigs["site/router"].Probe = "DNS" }},
		{"nil-config", func(c *MasterConfig) { c.ProbeConfigs["site/router"] = nil }},
		{"unsupported", func(c *MasterConfig) { c.ProbeConfigs["site/router"].Interface = "eth0" }},
		{"invalid-source", func(c *MasterConfig) { c.ProbeConfigs["site/router"].SourceAddress = "127.0.0.1;id" }},
		{"ipv6-fping-source", func(c *MasterConfig) { c.ProbeConfigs["site/router"].SourceAddress = "::1" }},
		{"mapped-fping-source", func(c *MasterConfig) { c.ProbeConfigs["site/router"].SourceAddress = "::ffff:127.0.0.1" }},
		{"tos-overflow", func(c *MasterConfig) { c.ProbeConfigs["site/router"].TOS = "256" }},
		{"tos-hex-overflow", func(c *MasterConfig) { c.ProbeConfigs["site/router"].TOS = "0x100" }},
		{"tos-negative", func(c *MasterConfig) { c.ProbeConfigs["site/router"].TOS = "-1" }},
		{"tos-injection", func(c *MasterConfig) { c.ProbeConfigs["site/router"].TOS = "0x20;id" }},
		{"tos-too-long", func(c *MasterConfig) { c.ProbeConfigs["site/router"].TOS = strings.Repeat("0", 33) }},
		{"dynamic", func(c *MasterConfig) { c.ProbeConfigs["site/router"].Host = "DYNAMIC" }},
		{"host-control", func(c *MasterConfig) { c.ProbeConfigs["site/router"].Host = "x'\n" }},
		{"zero-timeout", func(c *MasterConfig) { v := 0; c.ProbeConfigs["site/router"].TimeoutMillis = &v }},
		{"perl-rounding", func(c *MasterConfig) { v := 1001; c.ProbeConfigs["site/router"].TimeoutMillis = &v }},
		{"reserved", func(c *MasterConfig) {
			other := *c.ProbeConfigs["site/router"]
			other.Host = "other.example"
			c.Targets["site/probe"], c.Pings["site/probe"], c.ProbeConfigs["site/probe"] = c.Targets["site/router"], 3, &other
		}},
		{"prefix", func(c *MasterConfig) {
			other := *c.ProbeConfigs["site/router"]
			other.Host = "other.example"
			c.Targets["site"], c.Pings["site"], c.ProbeConfigs["site"] = c.Targets["site/router"], 3, &other
		}},
		{"duplicate-host", func(c *MasterConfig) {
			c.Targets["site/other"], c.Pings["site/other"], c.ProbeConfigs["site/other"] = c.Targets["site/router"], 3, c.ProbeConfigs["site/router"]
		}},
		{"deep-path", func(c *MasterConfig) {
			path := strings.Repeat("x/", 32) + "leaf"
			c.Targets[path], c.Pings[path], c.ProbeConfigs[path] = c.Targets["site/router"], 3, c.ProbeConfigs["site/router"]
			c.ProbeConfigs[path] = &SenderProbeConfig{Host: "other.example", Probe: "FPing", Step: 60, MinIntervalMillis: 10}
		}},
		{"heterogeneous", func(c *MasterConfig) {
			other := *c.ProbeConfigs["site/router"]
			other.Step, other.Host = 61, "other.example"
			c.Targets["site/other"], c.Pings["site/other"], c.ProbeConfigs["site/other"] = c.Targets["site/router"], 3, &other
		}},
		{"heterogeneous-pings", func(c *MasterConfig) {
			other := *c.ProbeConfigs["site/router"]
			other.Host = "other.example"
			c.Targets["site/other"], c.Pings["site/other"], c.ProbeConfigs["site/other"] = c.Targets["site/router"], 2, &other
		}},
		{"heterogeneous-source", func(c *MasterConfig) {
			other := *c.ProbeConfigs["site/router"]
			other.Host, other.SourceAddress = "other.example", "127.0.0.1"
			c.Targets["site/other"], c.Pings["site/other"], c.ProbeConfigs["site/other"] = c.Targets["site/router"], 3, &other
		}},
		{"heterogeneous-tos", func(c *MasterConfig) {
			other := *c.ProbeConfigs["site/router"]
			other.Host, other.TOS = "other.example", "0x20"
			c.Targets["site/other"], c.Pings["site/other"], c.ProbeConfigs["site/other"] = c.Targets["site/router"], 3, &other
		}},
		{"mixed-probes", func(c *MasterConfig) {
			other := *c.ProbeConfigs["site/router"]
			other.Host, other.Probe = "::1", "FPing6"
			c.Targets["site/other"], c.Pings["site/other"], c.ProbeConfigs["site/other"] = c.Targets["site/router"], 3, &other
		}},
		{"equivalent-ipv6", func(c *MasterConfig) {
			c.ProbeConfigs["site/router"].Host, c.ProbeConfigs["site/router"].Probe = "::1", "FPing6"
			other := *c.ProbeConfigs["site/router"]
			other.Host = "0:0:0:0:0:0:0:1"
			c.Targets["site/other"], c.Pings["site/other"], c.ProbeConfigs["site/other"] = c.Targets["site/router"], 3, &other
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := perlExportFixture()
			tc.edit(&cfg)
			if _, err := NewMaster(cfg); err == nil {
				t.Fatal("invalid configuration accepted")
			}
		})
	}
}

func TestPerlExportSenderIsolation(t *testing.T) {
	first, second := perlExportFixture(), perlExportFixture()
	second.SlaveName, second.Secret = "agent2", []byte("different")
	second.ProbeConfigs["site/router"].Host = "other.example"
	second.PerlExport.Binary = "/other/fping"
	group, err := NewMasterGroup([]MasterConfig{first, second})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ sender, secret, present, absent string }{
		{"agent1", "secret", "example.com", "other.example"},
		{"agent2", "different", "other.example", "/sender/bin/fping"},
	} {
		got := perlExportRequest(t, group, tc.sender, tc.secret, "", "0", true)
		if got.Code != 200 || !strings.Contains(got.Body.String(), tc.present) || strings.Contains(got.Body.String(), tc.absent) {
			t.Fatalf("sender %s got %d %q", tc.sender, got.Code, got.Body.String())
		}
	}
	if got := perlExportRequest(t, group, "agent2", "secret", "", "0", true); got.Code != 401 {
		t.Fatalf("cross-sender authentication: %d", got.Code)
	}
	second.Secret = append([]byte(nil), first.Secret...)
	second.PerlExport = nil
	if _, err := NewMasterGroup([]MasterConfig{first, second}); err == nil {
		t.Fatal("shared sender secret accepted")
	}
	first.PerlExport = nil
	if _, err := NewMasterGroup([]MasterConfig{first, second}); err != nil {
		t.Fatalf("shared secrets without Perl export should remain supported: %v", err)
	}
}

func TestPerlExportMixedBatchFailureAndNoChange(t *testing.T) {
	command, err := exec.LookPath("rrdtool")
	if err != nil {
		t.Skip("rrdtool unavailable")
	}
	dir := t.TempDir()
	cfg := perlExportFixture()
	cfg.JournalFile = filepath.Join(dir, "journal")
	for _, path := range []string{"site/router", "site/other"} {
		store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: command,
			Filename: filepath.Join(dir, strings.ReplaceAll(path, "/", "_")+".rrd"), Step: 60, Pings: 3,
			Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
		if err != nil {
			t.Fatal(err)
		}
		cfg.Targets[path], cfg.Pings[path] = store, 3
		probe := *cfg.ProbeConfigs["site/router"]
		probe.Host = strings.ReplaceAll(path, "/", ".") + ".example"
		cfg.ProbeConfigs[path] = &probe
	}
	fail := true
	cfg.DurableUpdate = func(path string, _ int64, _ []string) error {
		if fail && path == "site/other" {
			return errors.New("injected failure")
		}
		return nil
	}
	master, err := NewMaster(cfg)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Unix() - 10
	data := fmt.Sprintf("/site/router\t%d\tU:1:0.02:0.01:0.02:U\n/site/other\t%d\tU:1:0.03:0.02:0.03:U", stamp, stamp)
	for _, generation := range []string{"0", "42"} {
		got := perlExportRequest(t, master, "agent1", "secret", data, generation, true)
		if got.Code != http.StatusConflict || strings.Contains(got.Header().Get("Content-Type"), "smokeping-config") {
			t.Fatalf("failed batch acknowledged: %d %v", got.Code, got.Header())
		}
	}
	fail = false
	got := perlExportRequest(t, master, "agent1", "secret", data, "0", true)
	if got.Code != 200 || got.Header().Get("Content-Type") != "application/smokeping-config" {
		t.Fatalf("replayed batch: %d %v %s", got.Code, got.Header(), got.Body.String())
	}
	got = perlExportRequest(t, master, "agent1", "secret", data, "42", true)
	if got.Code != 200 || got.Body.String() != "OK\n" {
		t.Fatalf("no-change replay: %d %s", got.Code, got.Body.String())
	}
	for _, path := range []string{"site/router", "site/other"} {
		output, err := exec.Command(command, "lastupdate", filepath.Join(dir, strings.ReplaceAll(path, "/", "_")+".rrd")).CombinedOutput()
		if err != nil || !strings.Contains(string(output), fmt.Sprint(stamp)+":") {
			t.Fatalf("missing persisted %s: %s (%v)", path, output, err)
		}
	}
}

func TestPerlExportRealSenderDurableReplay(t *testing.T) {
	perl := perlBaseforkFixture(t)
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "fping")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\ncase \"$1\" in -v) echo 'fping: Version 5.0';; -h) echo ' -S -O -k ';; *) echo 'localhost : 1.0';; esac\n"), 0700); err != nil {
		t.Fatal(err)
	}
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: command,
		Filename: filepath.Join(dir, "target.rrd"), Step: 60, Pings: 3, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := perlExportFixture()
	cfg.Targets["site/router"] = store
	cfg.PerlExport.DataDir, cfg.PerlExport.Binary = dir, binary
	cfg.JournalFile = filepath.Join(dir, "journal")
	calls := 0
	cfg.DurableUpdate = func(string, int64, []string) error {
		calls++
		if calls == 1 {
			return errors.New("injected durable failure")
		}
		return nil
	}
	hostInterval, timeout := 1500, 750
	cfg.ProbeConfigs["site/router"].HostIntervalMillis = &hostInterval
	cfg.ProbeConfigs["site/router"].TimeoutMillis = &timeout
	cfg.ProbeConfigs["site/router"].PacketSize = 100
	cfg.ProbeConfigs["site/router"].UseStdout = true
	cfg.ProbeConfigs["site/router"].TOS = "0x20"
	master, err := NewMaster(cfg)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(master)
	defer server.Close()
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	certFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(certFile, cert, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PERL_LWP_SSL_CA_FILE", certFile)
	t.Setenv("NO_PROXY", "127.0.0.1,localhost")
	const script = `
use strict; use warnings;
use Storable qw(nstore);
use Smokeping;
use Smokeping::Slave;
my ($url, $dir, $timestamp, $binary) = @ARGV;
my $sc = {cache_dir=>$dir, pid_dir=>$dir, master_url=>$url, slave_name=>'agent1', shared_secret=>'secret'};
nstore(["/site/router\t$timestamp\tU:1:0.02:0.01:0.02:U"], "$dir/data.cache");
my $cfg = {__last=>0, Targets=>{}};
die "failure acknowledged" if defined Smokeping::Slave::submit_results($sc, $cfg, undef, {});
die "failed batch not retained" unless -f "$dir/data.cache";
my $new = Smokeping::Slave::submit_results($sc, $cfg, undef, {});
die "no config received" unless ref($new) eq 'HASH' && $new->{__last} == 42;
die "successful batch retained" if -e "$dir/data.cache";
my $probes = Smokeping::load_probes($new);
my $p = $probes->{FPing};
die "wrong initialized probe" unless $p->binary eq $binary && $p->step == 60 && $p->pings == 3
 && $p->{properties}{mininterval} == 0.01 && $p->{properties}{hostinterval} == 1.5
 && $p->{properties}{timeout} == 0.75 && $p->{properties}{packetsize} == 100
 && $p->{properties}{usestdout} eq 'true' && $p->{properties}{tos} eq '0x20';
Smokeping::add_targets($new, $probes, $new->{Targets}, $dir);
die "wrong target" unless @{$p->addresses} == 1 && $p->addresses->[0] eq 'example.com';
`
	cmd := exec.Command(perl, "-I", senderOracleLib(t), "-e", script, server.URL+"/smokeping", dir, fmt.Sprint(time.Now().Unix()-10), binary)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("real Perl sender: %v: %s", err, output)
	}
	if calls != 2 {
		t.Fatalf("durable replay calls = %d, want 2", calls)
	}
	raw, err := exec.Command(command, "lastupdate", filepath.Join(dir, "target.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(raw), "U 1 0.02 0.01 0.02 U") {
		t.Fatalf("persisted data: %s (%v)", raw, err)
	}
}
