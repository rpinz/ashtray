package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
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
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestPerlSenderExportStoppedRollback(t *testing.T) {
	for _, tc := range []struct{ probe, host string }{{"FPing", "localhost"}, {"FPing6", "::1"}} {
		t.Run(tc.probe, func(t *testing.T) {
			testPerlSenderExportStoppedRollback(t, tc.probe, tc.host)
		})
	}
}

func testPerlSenderExportStoppedRollback(t *testing.T, probe, host string) {
	t.Helper()
	dir := t.TempDir()
	home, archive := filepath.Join(dir, "home"), filepath.Join(dir, "state.tar.gz")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(home, "perl-export.json")
	sourcePath := filepath.Join(home, "smokeping.conf")
	oldSource, newSource := "127.0.0.1", "127.0.0.2"
	if probe == "FPing6" {
		oldSource, newSource = "::1", "::2"
	}
	t.Setenv("ASHTRAY_PERL_SENDER_EXPORT_CONFIG", configPath)
	writeConfig := func(generation int, binary string) {
		t.Helper()
		data := fmt.Sprintf(`{"senders":[{"name":"agent1","generation":%d,"datadir":"/sender/data","binary":%q}]}`, generation, binary)
		if err := os.WriteFile(configPath, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeSource := func(source string) {
		t.Helper()
		native := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 60
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ %s
binary = /bin/fping
sourceaddress = %s
*** Slaves ***
secrets = unused
+ agent1
display_name = First
color = aabbcc
*** Targets ***
probe = %s
nomasterpoll = yes
+ target
host = %s
slaves = agent1
`, filepath.Join(home, "rrd"), probe, source, probe, host)
		if err := os.WriteFile(sourcePath, []byte(native), 0600); err != nil {
			t.Fatal(err)
		}
	}
	runTransfer := func(args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "bash", append([]string{"../../Ctl/maintenance/state-transfer.sh"}, args...)...)
		cmd.Env = append(os.Environ(), "ASHTRAY_STOPPED=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("state transfer: %v: %s", err, output)
		}
	}
	poll := func(generation int) (string, string) {
		t.Helper()
		cfg, err := LoadSmokePingConfig(home, sourcePath)
		if err != nil {
			t.Fatal(err)
		}
		cfg.SmokeMaster = &SmokeMasterConfig{TLS: &tls.Config{}, Senders: []SmokeMasterSender{{Name: "agent1"}}}
		exports, err := loadPerlSenderExports(cfg)
		if err != nil {
			t.Fatal(err)
		}
		master, err := smokeping.NewMaster(smokeping.MasterConfig{
			SlaveName: "agent1", Secret: []byte("fixture-secret"),
			Targets: map[string]*rrd.SmokeOutput{"target": {}}, Pings: map[string]int{"target": 3},
			ProbeConfigs: map[string]*smokeping.SenderProbeConfig{"target": cfg.SmokeSenderConfigs[smokeSourceID("target")]},
			PerlExport:   exports["agent1"],
		})
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewTLSServer(master)
		defer server.Close()
		client := server.Client()
		defer client.CloseIdleConnections()
		mac := hmac.New(md5.New, []byte("fixture-secret"))
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for _, field := range [][2]string{{"slave", "agent1"}, {"key", hex.EncodeToString(mac.Sum(nil))},
			{"protocol", "2"}, {"config_time", fmt.Sprint(generation)}, {"data", ""}} {
			if err := form.WriteField(field[0], field[1]); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		response, err := client.Post(server.URL+"/smokeping", form.FormDataContentType(), &body)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("sender poll: HTTP %d: %s (%v)", response.StatusCode, data, err)
		}
		if response.Header.Get("Content-Type") == "application/smokeping-config" {
			mac := hmac.New(md5.New, []byte("fixture-secret"))
			_, _ = mac.Write(data)
			if response.Header.Get("Key") != hex.EncodeToString(mac.Sum(nil)) {
				t.Fatal("invalid configuration MAC")
			}
		}
		return response.Header.Get("Content-Type"), string(data)
	}

	writeConfig(100, "/sender/fping-old")
	writeSource(oldSource)
	runTransfer("backup", home, archive)
	writeConfig(101, "/sender/fping-new")
	writeSource(newSource)
	if kind, body := poll(0); kind != "application/smokeping-config" ||
		!strings.Contains(body, "/sender/fping-new") || !strings.Contains(body, "'__last'=>101") ||
		!strings.Contains(body, "'sourceaddress'=>'"+newSource+"'") {
		t.Fatalf("current generation: %s %q", kind, body)
	}
	runTransfer("restore", archive, home)
	rollback, err := filepath.Glob(home + ".rollback.*")
	if err != nil || len(rollback) != 1 {
		t.Fatalf("previous state not retained: %v (%v)", rollback, err)
	}
	previous, err := os.ReadFile(filepath.Join(rollback[0], "perl-export.json"))
	if err != nil || !bytes.Contains(previous, []byte("/sender/fping-new")) {
		t.Fatalf("previous export configuration not retained: %v", err)
	}
	previousSource, err := os.ReadFile(filepath.Join(rollback[0], "smokeping.conf"))
	if err != nil || !bytes.Contains(previousSource, []byte("sourceaddress = "+newSource)) {
		t.Fatalf("previous source address not retained: %q (%v)", previousSource, err)
	}
	if kind, body := poll(101); kind != "text/plain" || body != "OK\n" {
		t.Fatalf("older restored generation unexpectedly refreshed sender: %s %q", kind, body)
	}
	writeConfig(102, "/sender/fping-old")
	if kind, body := poll(101); kind != "application/smokeping-config" ||
		!strings.Contains(body, "/sender/fping-old") || !strings.Contains(body, "'__last'=>102") ||
		!strings.Contains(body, "'"+probe+"'") || !strings.Contains(body, host) ||
		!strings.Contains(body, "'sourceaddress'=>'"+oldSource+"'") {
		t.Fatalf("new rollback generation: %s %q", kind, body)
	}
}
