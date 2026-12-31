package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPerlSenderExportReceiverRuntime(t *testing.T) {
	for _, tc := range []struct{ probe, host string }{{"FPing", "localhost"}, {"FPing6", "::1"}} {
		t.Run(tc.probe, func(t *testing.T) {
			testPerlSenderExportReceiverRuntime(t, tc.probe, tc.host)
		})
	}
}

func testPerlSenderExportReceiverRuntime(t *testing.T, probe, host string) {
	t.Helper()
	source := "127.0.0.2"
	if probe == "FPing6" {
		source = "::2"
	}
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "smokeping.conf")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 60
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ %s
binary = /bin/fping
sourceaddress = %s
tos = 0x20
*** Slaves ***
secrets = unused
+ agent1
display_name = First
color = aabbcc
+ agent2
display_name = Second
color = 112233
*** Targets ***
probe = %s
nomasterpoll = yes
+ first
host = %s
slaves = agent1
+ second
host = 127.0.0.1
slaves = agent2
`, filepath.Join(dir, "rrd"), probe, source, probe, host)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	for name, store := range cfg.SmokeRRD {
		store.Command = rrdtool
		cfg.SmokeRRD[name] = store
	}
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	secret2 := filepath.Join(dir, "secret2")
	if err := os.WriteFile(secret2, []byte("other-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	exportFile := filepath.Join(dir, "export.json")
	binary, marker := filepath.Join(dir, "sender-fping"), filepath.Join(dir, "executed")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf invoked > \"$FPING_FIXTURE_MARKER\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	exportConfig := fmt.Sprintf(`{"senders":[{"name":"agent1","generation":10,"datadir":%q,"binary":%q}]}`, dir, binary)
	if err := os.WriteFile(exportFile, []byte(exportConfig), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_PERL_SENDER_EXPORT_CONFIG", exportFile)
	certServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer certServer.Close()
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reserved.Addr().String()
	reserved.Close()
	cfg.SmokeMaster = &SmokeMasterConfig{Listen: address, TLS: certServer.TLS.Clone(),
		Senders: []SmokeMasterSender{{Name: "agent1", SecretFile: secret}, {Name: "agent2", SecretFile: secret2}}}
	dashboard, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done, ready := make(chan error, 1), make(chan struct{})
	go func() { done <- RunReady(ctx, dashboard, cfg, func() { close(ready) }) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("receiver stopped: %v", err)
		}
	}()
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatalf("receiver startup: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("receiver startup timeout")
	}
	client := certServer.Client()
	defer client.CloseIdleConnections()
	submit := func(sender, secret string) (*http.Response, string) {
		t.Helper()
		mac := hmac.New(md5.New, []byte(secret))
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for _, field := range [][2]string{{"slave", sender}, {"key", hex.EncodeToString(mac.Sum(nil))},
			{"protocol", "2"}, {"config_time", "0"}, {"data", ""}} {
			if err := form.WriteField(field[0], field[1]); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		response, err := client.Post("https://"+address+"/smokeping", form.FormDataContentType(), &body)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		return response, string(data)
	}
	response, body := submit("agent1", "fixture-secret")
	mac := hmac.New(md5.New, []byte("fixture-secret"))
	_, _ = io.WriteString(mac, body)
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "application/smokeping-config" ||
		response.Header.Get("Key") != hex.EncodeToString(mac.Sum(nil)) ||
		!strings.Contains(body, binary) || !strings.Contains(body, dir) ||
		!strings.Contains(body, host) || !strings.Contains(body, "'"+probe+"'") ||
		!strings.Contains(body, "'sourceaddress'=>'"+source+"'") || strings.Contains(body, "127.0.0.1") ||
		!strings.Contains(body, "'tos'=>'0x20'") ||
		strings.Contains(body, "fixture-secret") || strings.Contains(body, "/bin/fping") {
		t.Fatalf("unexpected opt-in export: HTTP %d %q", response.StatusCode, body)
	}
	response, _ = submit("agent2", "other-secret")
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("sender without opt-in received HTTP %d, want 400", response.StatusCode)
	}
	t.Run("real Perl sender", func(t *testing.T) {
		if os.Getenv("PERL_CGI_LIB") == "" {
			t.Skip("set retained Perl/RRD fixture paths for the sender oracle")
		}
		var libraries []string
		for _, name := range []string{"PERL_CGI_LIB", "PERL_GRAMMAR_LIB", "PERL_HMAC_LIB", "PERL_DNS_LIB", "RRDS_PERL_LIB"} {
			value := os.Getenv(name)
			if value == "" {
				t.Fatalf("set %s for the sender oracle", name)
			}
			libraries = append(libraries, value)
		}
		rrdLib := os.Getenv("RRDTOOL_LIB_DIR")
		if rrdLib == "" {
			t.Fatal("set RRDTOOL_LIB_DIR for the sender oracle")
		}
		libraries = append(libraries, os.Getenv("PERL5LIB"))
		t.Setenv("PERL5LIB", strings.Join(libraries, string(os.PathListSeparator)))
		t.Setenv("LD_LIBRARY_PATH", rrdLib+string(os.PathListSeparator)+os.Getenv("LD_LIBRARY_PATH"))
		t.Setenv("NO_PROXY", "127.0.0.1,localhost")
		t.Setenv("no_proxy", "127.0.0.1,localhost")
		t.Setenv("FPING_FIXTURE_MARKER", marker)
		ca := filepath.Join(dir, "receiver-ca.pem")
		if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certServer.Certificate().Raw}), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PERL_LWP_SSL_CA_FILE", ca)
		t.Setenv("SSL_CERT_FILE", ca)
		lib := os.Getenv("SMOKEPING_SENDER_ORACLE_LIB")
		if lib == "" {
			lib = "../../SmokePing/lib"
		}
		const script = `
use strict; use warnings; use Smokeping;
my ($url, $dir, $secret, $probe, $source) = @ARGV;
my $cfg = Smokeping::load_cfg_slave({
 'master-url' => $url, 'cache-dir' => $dir, 'shared-secret' => $secret,
 'slave-name' => 'agent1', 'pid-dir' => $dir
});
die "sender bootstrap failed" unless $cfg->{slave_name} eq 'agent1';
my $export = Smokeping::Slave::submit_results($cfg, {});
die "source address missing" unless $export->{Probes}{$probe}{sourceaddress} eq $source;
die "TOS missing" unless $export->{Probes}{$probe}{tos} eq '0x20';
`
		oracleCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		cmd := exec.CommandContext(oracleCtx, "perl", "-I", lib, "-e", script, "https://"+address+"/smokeping", dir, secret, probe, source)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("Perl sender bootstrap failed: %v: %s", err, output)
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("sender did not execute its provisioned binary: %v", err)
		}
	})
}
