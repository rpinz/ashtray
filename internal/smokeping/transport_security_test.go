package smokeping

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSlaveTransportPolicyAndCertificateVerification(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintln(w, "OK")
	}))
	defer server.Close()

	cfg := slaveFixture(t, "http://example.test/smokeping")
	cfg.AllowProtocol2HTTP = false
	if _, err := NewSlaveOutput(context.Background(), cfg); err == nil {
		t.Fatal("plaintext sender accepted without opt-in")
	}
	cfg.AllowProtocol2HTTP = true
	if _, err := NewSlaveOutput(context.Background(), cfg); err != nil {
		t.Fatalf("opted-in plaintext rejected: %v", err)
	}
	cfg.MasterURL = server.URL
	cfg.AllowProtocol2HTTP = false
	output, err := NewSlaveOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := output.Emit(slaveSample(1700000000)); err != nil {
		t.Fatal(err)
	}
	if len(output.spool.Records) != 1 {
		t.Fatal("untrusted TLS certificate accepted")
	}
	output.client.Transport = server.Client().Transport
	if err := output.flush(); err != nil || len(output.spool.Records) != 0 {
		t.Fatalf("trusted TLS retry failed: %v", err)
	}
}
