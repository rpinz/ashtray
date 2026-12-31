package smokeping

import (
	"context"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckCertificateRequiresTrustedTLSAndReportsWarning(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		requests.Add(1)
	}))
	defer server.Close()
	host, rawPort, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "https://"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil {
		t.Fatal(err)
	}
	target := CertificateWatchTarget{
		Path: "site/service", Host: host, Port: port, Timeout: time.Second, WarnBefore: 24 * time.Hour,
	}
	now := time.Now()
	untrusted := CheckCertificate(context.Background(), target, now)
	if untrusted.State != "error" || untrusted.Err == nil || requests.Load() != 0 {
		t.Fatalf("untrusted certificate was accepted or HTTP request was sent: %+v requests=%d", untrusted, requests.Load())
	}

	certificate := server.Certificate()
	roots := x509.NewCertPool()
	roots.AddCert(certificate)
	trusted := checkCertificate(context.Background(), target, now, roots)
	if trusted.State != "healthy" || trusted.Err != nil || trusted.ExpiresAt.IsZero() {
		t.Fatalf("trusted certificate check failed: %+v", trusted)
	}
	target.WarnBefore = trusted.Remaining + time.Second
	warning := checkCertificate(context.Background(), target, now, roots)
	if warning.State != "warning" || warning.Err != nil {
		t.Fatalf("certificate threshold did not produce warning: %+v", warning)
	}
	if requests.Load() != 0 {
		t.Fatalf("certificate check sent HTTP traffic: %d requests", requests.Load())
	}
}

func TestCheckCertificateHonorsBoundedTimeout(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			defer conn.Close()
			time.Sleep(150 * time.Millisecond)
		}
	}()
	host, rawPort, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(rawPort)
	start := time.Now()
	result := CheckCertificate(context.Background(), CertificateWatchTarget{
		Host: host, Port: port, Timeout: 20 * time.Millisecond, WarnBefore: time.Hour,
	}, time.Now())
	if result.State != "error" || result.Err == nil || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("timeout was not bounded: elapsed=%s result=%+v", time.Since(start), result)
	}
}

func TestCertificateWatchConfigIsOptInAndBounded(t *testing.T) {
	disabled, err := Parse(strings.NewReader(minimalConfig))
	if err != nil {
		t.Fatal(err)
	}
	if len(disabled.CertificateWatches) != 0 {
		t.Fatalf("certificate checks are not opt-in: %+v", disabled.CertificateWatches)
	}

	input := strings.Replace(minimalConfig, "*** Targets ***", `*** Alerts ***
to = |/bin/true
from = alerts@example.invalid
+ certificate
type = rtt
pattern = >1
comment = certificate notifications
*** Targets ***`, 1)
	input = strings.Replace(input, "probe = FPing", `probe = FPing
alerts = certificate
certificate_watch = yes
certificate_port = 8443
certificate_timeout = 2.5
certificate_warn_days = 14
certificate_interval = 3600`, 1)
	enabled, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(enabled.CertificateWatches) != len(enabled.Targets) {
		t.Fatalf("watch inheritance mismatch: watches=%+v targets=%+v", enabled.CertificateWatches, enabled.Targets)
	}
	for _, watch := range enabled.CertificateWatches {
		if watch.Port != 8443 || watch.Timeout != 2500*time.Millisecond ||
			watch.WarnBefore != 14*24*time.Hour || watch.Interval != time.Hour {
			t.Errorf("unexpected certificate watch config: %+v", watch)
		}
	}
	filtered, err := FilterTargets(enabled, []string{"^/site1/"})
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered.CertificateWatches) != 2 {
		t.Fatalf("path filter retained unselected certificate watches: %+v", filtered.CertificateWatches)
	}
	for _, watch := range filtered.CertificateWatches {
		if !strings.HasPrefix(watch.Path, "site1/") {
			t.Errorf("path filter retained watch for %q", watch.Path)
		}
	}
	disabledChild := strings.Replace(input, "+ site2\n", "+ site2\ncertificate_watch = no\n", 1)
	overridden, err := Parse(strings.NewReader(disabledChild))
	if err != nil {
		t.Fatal(err)
	}
	if len(overridden.CertificateWatches) != len(enabled.CertificateWatches)-1 {
		t.Fatalf("child opt-out did not override inherited watch: %+v", overridden.CertificateWatches)
	}
	assigned := strings.Replace(input, "*** Targets ***", `*** Slaves ***
secrets = /data/secrets
+ edge
display_name = Edge
color = 123456
*** Targets ***`, 1)
	assigned = strings.Replace(assigned, "+ site1\n", "+ site1\nslaves = edge\n", 1)
	assignedConfig, err := Parse(strings.NewReader(assigned))
	if err != nil {
		t.Fatal(err)
	}
	senderConfig, err := FilterTargetsForSender(assignedConfig, "edge")
	if err != nil {
		t.Fatal(err)
	}
	if len(senderConfig.CertificateWatches) != 2 {
		t.Fatalf("sender filter lost or retained wrong certificate watches: %+v", senderConfig.CertificateWatches)
	}
	for _, watch := range senderConfig.CertificateWatches {
		if !strings.HasPrefix(watch.Path, "site1/") {
			t.Errorf("sender filter retained unassigned watch for %q", watch.Path)
		}
	}
}

func TestCertificateWatchConfigRejectsUnsafeOrIncompleteSettings(t *testing.T) {
	base := strings.Replace(minimalConfig, "*** Targets ***", `*** Alerts ***
to = |/bin/true
from = alerts@example.invalid
+ certificate
type = rtt
pattern = >1
comment = certificate notifications
*** Targets ***`, 1)
	for _, setting := range []string{
		"certificate_watch = maybe",
		"certificate_watch = yes\ncertificate_timeout = 31",
		"certificate_watch = yes\ncertificate_timeout = 0",
		"certificate_watch = yes\ncertificate_port = 65536",
		"certificate_watch = yes\ncertificate_warn_days = 0",
		"certificate_watch = yes\ncertificate_interval = 59",
		"certificate_watch = yes\ncertificate_interval = 86401",
		"certificate_timeout = 1",
	} {
		input := strings.Replace(base, "probe = FPing", "probe = FPing\nalerts = certificate\n"+setting, 1)
		if _, err := Parse(strings.NewReader(input)); err == nil {
			t.Errorf("accepted certificate watch settings %q", setting)
		}
	}
	noAlerts := strings.Replace(minimalConfig, "probe = FPing", "probe = FPing\ncertificate_watch = yes", 1)
	if _, err := Parse(strings.NewReader(noAlerts)); err == nil {
		t.Fatal("enabled certificate checks without configured alert channels")
	}
	watchConfig := strings.Replace(base, "probe = FPing", "probe = FPing\nalerts = certificate\ncertificate_watch = yes", 1)
	for _, host := range []string{"https://example.net", "user:pass@example.net", "example.net:443", "bad\nhost"} {
		hostConfig := strings.Replace(watchConfig, "host = router.example.net", "host = "+host, 1)
		if _, err := Parse(strings.NewReader(hostConfig)); err == nil {
			t.Errorf("accepted non-host certificate endpoint %q", host)
		}
	}
}
