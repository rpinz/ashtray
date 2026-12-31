package app

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDynamicRegistrationPolicyAndPeerAddress(t *testing.T) {
	sum := md5.Sum([]byte("secret"))
	cfg := Config{SmokeDynamicDir: t.TempDir(), SmokeDynamicTargets: map[string]string{
		"site/router": base64.RawStdEncoding.EncodeToString(sum[:]),
	}}
	if err := ValidateLegacyDynamicRegistration(cfg); err == nil {
		t.Fatal("dynamic registration accepted without opt-in")
	}
	if err := RunReady(context.Background(), nil, cfg, nil); err == nil {
		t.Fatal("runtime started dynamic registration without opt-in")
	}
	cfg.AllowLegacyDynamicRegistration = true
	if err := ValidateLegacyDynamicRegistration(cfg); err != nil {
		t.Fatal(err)
	}
	handler := smokeDynamicAddressHandler(http.NotFoundHandler(), cfg)
	req := httptest.NewRequest(http.MethodGet, "/?target=site.router&secret=secret", nil)
	req.RemoteAddr = "192.0.2.1:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.2")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("registration failed: %d", response.Code)
	}
	data, err := os.ReadFile(filepath.Join(cfg.SmokeDynamicDir, "site", "router.adr"))
	if err != nil || string(data) != "192.0.2.1\n" {
		t.Fatalf("unexpected peer address %q: %v", data, err)
	}
}
