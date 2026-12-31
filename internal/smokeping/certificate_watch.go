package smokeping

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"
)

const maxCertificateWatchTimeout = 30 * time.Second

// CertificateWatchResult describes one verified TLS certificate observation.
type CertificateWatchResult struct {
	State     string
	ExpiresAt time.Time
	Remaining time.Duration
	Err       error
}

// CheckCertificate performs a bounded, system-root-verified TLS handshake.
func CheckCertificate(ctx context.Context, target CertificateWatchTarget, now time.Time) CertificateWatchResult {
	return checkCertificate(ctx, target, now, nil)
}

func checkCertificate(ctx context.Context, target CertificateWatchTarget, now time.Time, roots *x509.CertPool) CertificateWatchResult {
	if validateCertificateHost(target.Host) != nil || target.Port < 1 || target.Port > 65535 ||
		target.Timeout <= 0 || target.Timeout > maxCertificateWatchTimeout ||
		target.WarnBefore <= 0 {
		return CertificateWatchResult{State: "error", Err: errors.New("invalid certificate watch settings")}
	}
	if now.IsZero() {
		now = time.Now()
	}
	ctx, cancel := context.WithTimeout(ctx, target.Timeout)
	defer cancel()
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: target.Timeout},
		Config: &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: target.Host,
			RootCAs:    roots,
		},
	}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(target.Host, strconv.Itoa(target.Port)))
	if err != nil {
		return CertificateWatchResult{State: "error", Err: fmt.Errorf("TLS certificate check for %s: %w", target.Host, err)}
	}
	defer conn.Close()
	tlsConn, ok := conn.(*tls.Conn)
	if !ok {
		return CertificateWatchResult{State: "error", Err: errors.New("TLS certificate check returned a non-TLS connection")}
	}
	state := tlsConn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		return CertificateWatchResult{State: "error", Err: errors.New("TLS peer presented no certificate")}
	}
	expires := state.PeerCertificates[0].NotAfter
	result := CertificateWatchResult{State: "healthy", ExpiresAt: expires, Remaining: expires.Sub(now)}
	if result.Remaining <= target.WarnBefore {
		result.State = "warning"
	}
	return result
}
