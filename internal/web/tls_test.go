package web

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDashboardTLSAndAuthentication(t *testing.T) {
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath, authPath := filepath.Join(dir, "cert"), filepath.Join(dir, "key"), filepath.Join(dir, "auth")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(certPath, certPEM, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(authPath, []byte("operator:password\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config, err := LoadDashboardTLS(certPath, keyPath)
	if err != nil || config.MinVersion != tls.VersionTLS12 {
		t.Fatalf("TLS configuration: %v", err)
	}
	auth, err := LoadDashboardAuth(authPath)
	if err != nil {
		t.Fatal(err)
	}
	dashboard, _ := NewDashboard(1)
	server := httptest.NewUnstartedServer(auth.Protect(dashboard.Handler()))
	server.Listener = tls.NewListener(server.Listener, config)
	server.Start()
	defer server.Close()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(certPEM) {
		t.Fatal("invalid fixture certificate")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}, Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	url := strings.Replace(server.URL, "http://", "https://", 1)
	for _, tc := range []struct {
		username, password string
		status             int
	}{
		{"", "", http.StatusUnauthorized},
		{"operator", "wrong", http.StatusUnauthorized},
		{"operator", "password", http.StatusOK},
	} {
		request, _ := http.NewRequest(http.MethodGet, url+"/fragments/targets", nil)
		if tc.username != "" {
			request.SetBasicAuth(tc.username, tc.password)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.status {
			t.Errorf("got %d, want %d", response.StatusCode, tc.status)
		}
	}
	if err := os.Chmod(keyPath, 0644); err != nil {
		t.Fatal(err)
	}
	for _, load := range []func(string, string) (*tls.Config, error){LoadDashboardTLS, LoadReceiverTLS, LoadMetricsTLS} {
		if _, err := load(certPath, keyPath); err == nil {
			t.Fatal("accepted a world-readable key")
		}
	}
	if err := os.Chmod(keyPath, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "key-link")
	if err := os.Symlink(keyPath, link); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{certPath, ""}, {"", keyPath}, {certPath, link}, {authPath, keyPath}} {
		for _, load := range []func(string, string) (*tls.Config, error){LoadDashboardTLS, LoadReceiverTLS, LoadMetricsTLS} {
			if _, err := load(pair[0], pair[1]); err == nil {
				t.Errorf("accepted invalid TLS paths %q", pair)
			}
		}
	}
}
