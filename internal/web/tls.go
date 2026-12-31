package web

import (
	"crypto/tls"
	"fmt"
)

// LoadDashboardTLS reads a certificate and owner-only private key.
func LoadDashboardTLS(certPath, keyPath string) (*tls.Config, error) {
	return loadServerTLS("dashboard", certPath, keyPath)
}

// LoadReceiverTLS reads a receiver certificate and owner-only private key.
func LoadReceiverTLS(certPath, keyPath string) (*tls.Config, error) {
	return loadServerTLS("receiver", certPath, keyPath)
}

// LoadMetricsTLS reads a metrics certificate and owner-only private key.
func LoadMetricsTLS(certPath, keyPath string) (*tls.Config, error) {
	return loadServerTLS("metrics", certPath, keyPath)
}

func loadServerTLS(scope, certPath, keyPath string) (*tls.Config, error) {
	if certPath == "" && keyPath == "" {
		return nil, nil
	}
	if certPath == "" || keyPath == "" {
		return nil, fmt.Errorf("%s TLS requires both certificate and private key", scope)
	}
	certPEM, err := readProtectedFile(certPath, scope+" TLS certificate", 1<<20, false)
	if err != nil {
		return nil, err
	}
	keyPEM, err := readProtectedFile(keyPath, scope+" TLS key", 64<<10, true)
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("invalid %s TLS certificate or key: %w", scope, err)
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}, nil
}
