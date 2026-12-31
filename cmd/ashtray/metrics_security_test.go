package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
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

func TestMetricsSecurityArguments(t *testing.T) {
	for _, args := range [][]string{
		{"--metrics-listen"},
		{"--metrics-listen="},
		{"--metrics-listen", "not-an-address", "start"},
		{"--metrics-listen", ":9099", "start"},
		{"--metrics-listen", "127.0.0.1:9099", "serve"},
		{"--metrics-auth-file"},
		{"--metrics-tls-cert", "cert", "start"},
		{"--metrics-tls-key", "key", "start"},
		{"--metrics-auth-file", "auth", "serve"},
	} {
		if err := run(args); err == nil || !strings.Contains(strings.ToLower(err.Error()), "metrics") {
			t.Errorf("arguments %q: expected metrics error, got %v", args, err)
		}
	}
}

func TestMetricsSecurityDaemon(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "ashtray")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, output)
	}

	fixture := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	certDER := fixture.TLS.Certificates[0].Certificate[0]
	keyDER, err := x509.MarshalPKCS8PrivateKey(fixture.TLS.Certificates[0].PrivateKey)
	fixture.Close()
	if err != nil {
		t.Fatal(err)
	}
	cert, key, auth, ping := filepath.Join(dir, "cert"), filepath.Join(dir, "key"), filepath.Join(dir, "auth"), filepath.Join(dir, "fping")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	files := map[string][]byte{
		cert: certPEM,
		key:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		auth: []byte("scraper:password\n"),
		ping: []byte("#!/bin/sh\nprintf 'localhost : 5\\n' >&2\n"),
	}
	for path, data := range files {
		mode := os.FileMode(0600)
		if path == ping {
			mode = 0700
		}
		if err := os.WriteFile(path, data, mode); err != nil {
			t.Fatal(err)
		}
	}
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := reserved.Addr().(*net.TCPAddr).Port
	reserved.Close()
	config := fmt.Sprintf(`probes:
  - name: latency
    type: fping
    command: %q
    interval: 1s
    output: [metrics]
    groups: [{name: hosts, hosts: [localhost]}]
plugins:
  - {name: metrics, type: prometheus, port: %d}
`, ping, port)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	start := exec.Command(binary, "--home", dir, "--metrics-auth-file", auth, "--metrics-tls-cert", cert, "--metrics-tls-key", key, "start")
	if output, err := start.CombinedOutput(); err != nil {
		t.Fatalf("start: %v: %s", err, output)
	}
	defer func() {
		cmd := exec.Command(binary, "--home", dir, "stop")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("stop: %v: %s", err, output)
		}
	}()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(certPEM) {
		t.Fatal("invalid fixture certificate")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}, Timeout: time.Second}
	defer client.CloseIdleConnections()
	url := fmt.Sprintf("https://127.0.0.1:%d/metrics", port)
	response, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized || !strings.Contains(response.Header.Get("WWW-Authenticate"), "Ashtray metrics") {
		t.Fatalf("unprotected metrics endpoint: %d", response.StatusCode)
	}
	wrong, _ := http.NewRequest(http.MethodGet, url, nil)
	wrong.SetBasicAuth("scraper", "wrong")
	response, err = client.Do(wrong)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("incorrect metrics credentials accepted: %d", response.StatusCode)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		request, _ := http.NewRequest(http.MethodGet, url, nil)
		request.SetBasicAuth("scraper", "password")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err == nil && response.StatusCode == http.StatusOK && strings.Contains(string(data), `packet_loss{host="localhost"} 0`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("authenticated metrics missing: %d %s (%v)", response.StatusCode, data, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
