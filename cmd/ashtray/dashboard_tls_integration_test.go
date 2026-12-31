package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestDashboardTLSCLI(t *testing.T) {
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	certPath, keyPath, authPath, configPath := filepath.Join(dir, "cert"), filepath.Join(dir, "key"), filepath.Join(dir, "auth"), filepath.Join(dir, "config")
	files := map[string][]byte{
		certPath: certPEM,
		keyPath:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		authPath: []byte("operator:password\n"),
		configPath: []byte(fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /bin/true
*** Targets ***
probe = FPing
nomasterpoll = yes
+ target
host = localhost
`, filepath.Join(dir, "data"))),
	}
	for path, data := range files {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reserved.Addr().String()
	reserved.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "--home", dir, "--smokeping-config", configPath,
		"--dashboard-listen", address, "--dashboard-auth-file", authPath, "--dashboard-tls-cert", certPath,
		"--dashboard-tls-key", keyPath, "start", "--no-fork")
	cmd.Env = append(os.Environ(), "ASHTRAY_GO_TEST_CHILD=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}, Timeout: time.Second}
	defer client.CloseIdleConnections()
	deadline := time.Now().Add(10 * time.Second)
	for {
		response, err := client.Get("https://" + address + "/fragments/targets")
		if err == nil {
			if _, err := io.Copy(io.Discard, response.Body); err != nil {
				response.Body.Close()
				t.Fatal(err)
			}
			response.Body.Close()
			if response.StatusCode != http.StatusUnauthorized {
				t.Fatalf("unauthenticated dashboard returned %d", response.StatusCode)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("TLS dashboard did not start: %v", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	request, _ := http.NewRequest(http.MethodGet, "https://"+address+"/fragments/targets", nil)
	request.SetBasicAuth("operator", "password")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		response.Body.Close()
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("authenticated dashboard returned %d", response.StatusCode)
	}
	client.CloseIdleConnections()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
