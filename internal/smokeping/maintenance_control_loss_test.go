package smokeping

import (
	"context"
	"crypto/x509"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMaintenanceControlLostContactDoesNotAcknowledge(t *testing.T) {
	path, cfg := receiverBarrierFixture(t)
	cfg.Start, cfg.End = time.Now().UTC().Add(-time.Minute), time.Now().UTC().Add(time.Minute)
	barrier, err := OpenReceiverMaintenanceBarrier(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer barrier.Close()
	secret := []byte(strings.Repeat("a", 32))
	handler, err := NewReceiverMaintenanceControlHandler(barrier, secret, func(ReceiverMaintenanceBarrierConfig) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	endpoint := server.URL + "/smokeping/maintenance"
	if err := SendMaintenanceControl(context.Background(), roots, endpoint, cfg, secret, "begin"); err != nil {
		server.Close()
		t.Fatal(err)
	}
	server.Close()
	if err := SendMaintenanceControl(context.Background(), roots, endpoint, cfg, secret, "ack"); err == nil {
		t.Fatal("lost contact produced an acknowledgement")
	}
	if err := barrier.ApplySample(cfg.End, cfg.Generation, func() error { t.Fatal("unacknowledged sample applied"); return nil }); err == nil {
		t.Fatal("lost contact permitted a sample")
	}
}
