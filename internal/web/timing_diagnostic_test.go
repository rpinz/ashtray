package web

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func timingListener(t *testing.T) (net.Listener, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln, ln.Addr().(*net.TCPAddr).Port
}

func TestTimingDiagnosticRestrictsDNSAnswers(t *testing.T) {
	ln, port := timingListener(t)
	m, err := NewTimingDiagnostics([]TimingTarget{{
		ID: "local", Host: "service.example", Port: port, Addresses: []string{"127.0.0.1"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	m.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.2")}, nil
	}
	r := m.measure(context.Background(), m.targets["local"])
	if r.DNS.Status != "complete" || r.TCP.Status != "not run" || r.Address != "" {
		t.Fatalf("unlisted DNS answer must not be dialled: %+v", r)
	}
	go func() {
		c, err := ln.Accept()
		if err == nil {
			_ = c.Close()
		}
	}()
	m.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.2"), netip.MustParseAddr("127.0.0.1")}, nil
	}
	r = m.measure(context.Background(), m.targets["local"])
	if r.Error != "" || r.Address != "127.0.0.1" || !r.DNS.Timed || !r.TCP.Timed || r.TLS.Timed {
		t.Fatalf("permitted address should be dialled and only completed phases timed: %+v", r)
	}
}

func TestTimingDiagnosticDNSDeadlineStopsLaterPhases(t *testing.T) {
	m, err := NewTimingDiagnostics([]TimingTarget{{
		ID: "name", Host: "service.example", Port: 443, TLS: true, Addresses: []string{"192.0.2.1"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	m.lookup = func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	r := m.measure(ctx, m.targets["name"])
	if r.DNS.Status != "failed" || r.DNS.Timed || r.TCP.Status != "not run" || r.TLS.Status != "not run" {
		t.Fatalf("timed-out DNS cannot produce later measurements: %+v", r)
	}
}

func TestTimingDiagnosticTCPFailureHasNoTiming(t *testing.T) {
	ln, port := timingListener(t)
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	m, err := NewTimingDiagnostics([]TimingTarget{{ID: "closed", Host: "127.0.0.1", Port: port, TLS: true}})
	if err != nil {
		t.Fatal(err)
	}
	r := m.measure(context.Background(), m.targets["closed"])
	if r.TCP.Status != "failed" || r.TCP.Timed || r.TLS.Status != "not run" || r.TLS.Timed {
		t.Fatalf("failed TCP must not be timed or followed by TLS: %+v", r)
	}
}

func TestTimingDiagnosticTLSVerification(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("diagnostic must not send HTTP")
	}))
	defer server.Close()
	addr := server.Listener.Addr().(*net.TCPAddr)
	m, err := NewTimingDiagnostics([]TimingTarget{{ID: "tls", Host: addr.IP.String(), Port: addr.Port, TLS: true}})
	if err != nil {
		t.Fatal(err)
	}
	r := m.measure(context.Background(), m.targets["tls"])
	if !r.TCP.Timed || r.TLS.Timed || r.TLS.Status != "failed" {
		t.Fatalf("untrusted TLS certificate must fail: %+v", r)
	}
	m.roots = x509.NewCertPool()
	m.roots.AddCert(server.Certificate())
	r = m.measure(context.Background(), m.targets["tls"])
	if r.Error != "" || !r.TLS.Timed || r.TLS.Status != "complete (verified)" {
		t.Fatalf("trusted TLS handshake should complete: %+v", r)
	}
	wrong := m.targets["tls"]
	wrong.Host = "wrong.example"
	r = m.measure(context.Background(), wrong)
	if r.TLS.Status != "failed" || r.TLS.Timed {
		t.Fatalf("wrong hostname must fail even with a trusted certificate: %+v", r)
	}
}

func TestTimingDiagnosticCancellation(t *testing.T) {
	ln, port := timingListener(t)
	m, err := NewTimingDiagnostics([]TimingTarget{{ID: "stall", Host: "127.0.0.1", Port: port, TLS: true}})
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			defer conn.Close()
			var data [1]byte
			_, _ = conn.Read(data[:])
			close(accepted)
			<-release
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { <-accepted; cancel() }()
	start := time.Now()
	r := m.measure(ctx, m.targets["stall"])
	if time.Since(start) > time.Second || !r.TCP.Timed || r.TLS.Status != "failed" || r.TLS.Timed {
		t.Fatalf("cancelled handshake must stop promptly without a TLS timing: %+v", r)
	}
}

func TestTimingDiagnosticHandlerAuthCSRFAndConfiguredTarget(t *testing.T) {
	ln, port := timingListener(t)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			_ = c.Close()
		}
	}()
	m, err := NewTimingDiagnostics([]TimingTarget{{ID: "one", Host: "127.0.0.1", Port: port}})
	if err != nil {
		t.Fatal(err)
	}
	auth := &DashboardAuth{user: sha256.Sum256([]byte("viewer")), password: sha256.Sum256([]byte("secret"))}
	handler := auth.Protect(m.Handler(http.NotFoundHandler()))
	request := func(method string, values url.Values, authenticated bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/diagnostics/timing", strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if authenticated {
			req.SetBasicAuth("viewer", "secret")
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := request("GET", nil, false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("diagnostic must be authenticated: %d", rec.Code)
	}
	if rec := request("POST", url.Values{"target": {"one"}}, true); rec.Code != http.StatusForbidden {
		t.Fatalf("diagnostic must reject missing CSRF token: %d", rec.Code)
	}
	if rec := request("POST", url.Values{"target": {"unknown"}, "token": {m.token}}, true); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown destination must be rejected: %d", rec.Code)
	}
	rec := request("POST", url.Values{"target": {"one"}, "token": {m.token}, "host": {"127.0.0.2"}, "port": {"1"}}, true)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "selected address 127.0.0.1") ||
		strings.Contains(rec.Body.String(), "%!f") || !strings.Contains(rec.Body.String(), "complete") {
		t.Fatalf("result should use the configured target and render elapsed phases: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("diagnostic results must not be cached")
	}
}

func TestTimingDiagnosticValidation(t *testing.T) {
	for _, target := range []TimingTarget{
		{ID: "a", Host: "example.com", Port: 443},
		{ID: "a", Host: "0.0.0.0", Port: 443},
		{ID: "a", Host: "example.com", Port: 443, Addresses: []string{"169.254.169.254"}},
		{ID: "a", Host: "https://example.com", Port: 443, Addresses: []string{"192.0.2.1"}},
		{ID: "../", Host: "127.0.0.1", Port: 1},
	} {
		if _, err := NewTimingDiagnostics([]TimingTarget{target}); err == nil {
			t.Errorf("accepted unsafe target: %+v", target)
		}
	}
	if _, err := NewTimingDiagnostics([]TimingTarget{{ID: "internal", Host: "192.168.1.1", Port: 443}}); err != nil {
		t.Fatal("explicit private addresses are allowed:", err)
	}
}

func TestTimingDiagnosticCapacity(t *testing.T) {
	m, err := NewTimingDiagnostics([]TimingTarget{{ID: "one", Host: "127.0.0.1", Port: 1}})
	if err != nil {
		t.Fatal(err)
	}
	m.slots <- struct{}{}
	m.slots <- struct{}{}
	values := url.Values{"target": {"one"}, "token": {m.token}}
	req := httptest.NewRequest("POST", "/diagnostics/timing", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	m.Handler(http.NotFoundHandler()).ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected bounded concurrency, got %d", rec.Code)
	}
}

func TestTimingDiagnosticDisabledByDefault(t *testing.T) {
	d, err := NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	d.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "/diagnostics/timing") {
		t.Fatalf("disabled diagnostic must not appear on the dashboard: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	d.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/diagnostics/timing", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disabled diagnostic route must not be available: %d", rec.Code)
	}
}
