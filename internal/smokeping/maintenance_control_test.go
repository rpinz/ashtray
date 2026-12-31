package smokeping

import (
	"bytes"
	"context"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMaintenanceControlAuthenticatesBarrierAcrossRestart(t *testing.T) {
	path, cfg := receiverBarrierFixture(t)
	cfg.Start, cfg.End = time.Now().UTC().Add(-time.Minute), time.Now().UTC().Add(time.Minute)
	barrier, err := OpenReceiverMaintenanceBarrier(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = barrier.Close() }()
	secret := []byte(strings.Repeat("a", 32))
	known, resets := true, 0
	reset := func(ReceiverMaintenanceBarrierConfig) error { known = false; resets++; return nil }
	handler, err := NewReceiverMaintenanceControlHandler(barrier, secret, reset)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	endpoint := server.URL + "/smokeping/maintenance"
	ctx := context.Background()
	if err := SendMaintenanceControl(ctx, nil, endpoint, cfg, secret, "begin"); err == nil || !known {
		t.Fatal("accepted a receiver certificate outside the trust store")
	}
	if err := SendMaintenanceControl(ctx, roots, endpoint, cfg, []byte(strings.Repeat("b", 32)), "begin"); err == nil || !known {
		t.Fatal("wrong secret reset the detector")
	}

	wrong := cfg
	wrong.Generation++
	if err := SendMaintenanceControl(ctx, roots, endpoint, wrong, secret, "begin"); err == nil || !known {
		t.Fatal("wrong generation reset the detector")
	}
	wrong = cfg
	wrong.Host = "different-host"
	if err := SendMaintenanceControl(ctx, roots, endpoint, wrong, secret, "begin"); err == nil || !known {
		t.Fatal("wrong target host reset the detector")
	}
	if err := SendMaintenanceControl(ctx, roots, endpoint, cfg, secret, "begin"); err != nil || known || resets != 1 {
		t.Fatalf("authenticated begin did not reset: %v", err)
	}
	// A real sender must durably persist its own receipt before acknowledging.
	receipt := filepath.Join(filepath.Dir(path), "sender-receipt")
	file, err := os.OpenFile(receipt, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("persisted"); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if err := dir.Sync(); err != nil {
		_ = dir.Close()
		t.Fatal(err)
	}
	_ = dir.Close()
	if err := SendMaintenanceControl(ctx, roots, endpoint, cfg, secret, "ack"); err != nil {
		t.Fatal(err)
	}
	server.Close()
	if err := barrier.Close(); err != nil {
		t.Fatal(err)
	}
	barrier, err = OpenReceiverMaintenanceBarrier(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := barrier.ApplySample(cfg.End, cfg.Generation-1, func() error { t.Fatal("old sample applied"); return nil }); err == nil {
		t.Fatal("accepted replay after restart")
	}
	if err := barrier.Resume(cfg.End, func(ReceiverMaintenanceBarrierConfig) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := barrier.ApplySample(cfg.End, cfg.Generation, func() error { known = true; return nil }); err != nil || !known {
		t.Fatal("authenticated generation could not resume after expiry")
	}
}

func TestMaintenanceControlRejectsUnsafeRequestsAndResponses(t *testing.T) {
	path, cfg := receiverBarrierFixture(t)
	cfg.Start, cfg.End = time.Now().UTC().Add(-time.Minute), time.Now().UTC().Add(time.Minute)
	barrier, err := OpenReceiverMaintenanceBarrier(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer barrier.Close()
	secret := []byte(strings.Repeat("a", 32))
	handler, err := NewReceiverMaintenanceControlHandler(barrier, secret, func(ReceiverMaintenanceBarrierConfig) error {
		t.Fatal("invalid request reached the reset")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	plain := httptest.NewServer(handler)
	defer plain.Close()
	if err := SendMaintenanceControl(context.Background(), nil, plain.URL+"/smokeping/maintenance", cfg, secret, "begin"); err == nil {
		t.Fatal("accepted plaintext control")
	}
	duplicate := []byte(`{"version":1,"version":1}`)
	req := httptest.NewRequest(http.MethodPost, "https://example.test/smokeping/maintenance", bytes.NewReader(duplicate))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Ashtray-Maintenance-MAC", maintenanceControlMAC(secret, "ashtray-maintenance-request-v1\x00", duplicate))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code == http.StatusOK {
		t.Fatal("accepted duplicate fields")
	}
	forged := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Ashtray-Maintenance-MAC", strings.Repeat("00", 32))
		_, _ = w.Write([]byte(`{}`))
	}))
	defer forged.Close()
	roots := x509.NewCertPool()
	roots.AddCert(forged.Certificate())
	if err := SendMaintenanceControl(context.Background(), roots, forged.URL+"/smokeping/maintenance", cfg, secret, "begin"); err == nil {
		t.Fatal("accepted forged response")
	}
}
