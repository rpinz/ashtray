package main

import (
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSmokePingPerlBootstrapDaemon(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "ashtray")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, output)
	}
	ping, configPath, secretPath := filepath.Join(dir, "fping"), filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ local
host = localhost
`, filepath.Join(dir, "data"), ping)
	for path, data := range map[string][]byte{
		ping: []byte("#!/bin/sh\nprintf 'localhost : 5 5 5\\n' >&2\n"), configPath: []byte(config), secretPath: []byte("secret\n"),
	} {
		mode := os.FileMode(0600)
		if path == ping {
			mode = 0700
		}
		if err := os.WriteFile(path, data, mode); err != nil {
			t.Fatal(err)
		}
	}
	var generation atomic.Int64
	generation.Store(100)
	received := make(chan string, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		data := r.FormValue("data")
		if data == "" {
			if r.FormValue("config_time") != "0" || r.FormValue("slave") != "agent1" {
				t.Error("invalid initial bootstrap")
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			body := fmt.Sprintf(`$VAR1 = {'__last'=>%d,'General'=>{},'Database'=>{'step'=>10,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},'Probes'=>{'FPing'=>{'binary'=>'/remote/not-used'}},'Targets'=>{'probe'=>'FPing','site'=>{'router'=>{'host'=>'localhost'}}}};`, generation.Load())
			mac := hmac.New(md5.New, []byte("secret"))
			_, _ = mac.Write([]byte(body))
			w.Header().Set("Content-Type", "application/smokeping-config")
			w.Header().Set("Protocol", "2")
			w.Header().Set("Key", hex.EncodeToString(mac.Sum(nil)))
			_, _ = fmt.Fprint(w, body)
			return
		}
		if r.FormValue("config_time") != "9223372036854775807" {
			t.Error("sample submission unexpectedly requested configuration")
		}
		select {
		case received <- data:
		default:
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprintln(w, "OK")
	}))
	defer server.Close()
	certPath := filepath.Join(dir, "ca.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(certPath, cert, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--smokeping-config", configPath, "--master-url", server.URL + "/smokeping",
		"--slave-name", "agent1", "--shared-secret", secretPath, "--perl-bootstrap", "start"}
	start := func() ([]byte, error) {
		cmd := exec.Command(binary, args...)
		cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+certPath)
		return cmd.CombinedOutput()
	}
	if output, err := start(); err != nil {
		t.Fatalf("start: %v: %s", err, output)
	}
	running := true
	defer func() {
		if running {
			cmd := exec.Command(binary, "--smokeping-config", configPath, "stop")
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("stop: %v: %s", err, output)
			}
		}
	}()
	select {
	case data := <-received:
		if !strings.HasPrefix(data, "/site/router\t") {
			t.Fatalf("unexpected submitted result: %q", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bootstrapped sender did not submit a result")
	}
	stop := exec.Command(binary, "--smokeping-config", configPath, "stop")
	if output, err := stop.CombinedOutput(); err != nil {
		t.Fatalf("stop: %v: %s", err, output)
	}
	running = false
	generation.Store(99)
	output, err := start()
	if err == nil {
		running = true
		t.Fatal("stale restart was accepted")
	}
	if !strings.Contains(string(output), "stale Perl sender configuration") {
		t.Fatalf("unexpected stale restart error: %v %s", err, output)
	}
}
