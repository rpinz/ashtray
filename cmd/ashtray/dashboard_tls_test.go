package main

import (
	"strings"
	"testing"
)

func TestDashboardTLSArguments(t *testing.T) {
	for _, args := range [][]string{
		{"--dashboard-tls-cert"},
		{"--dashboard-tls-key="},
		{"--dashboard-tls-cert", "cert", "start"},
		{"--dashboard-tls-key", "key", "start"},
		{"--dashboard-tls-cert", "cert", "--dashboard-tls-key", "key", "stop"},
		{"--dashboard-tls-cert", "cert", "--dashboard-tls-key", "key", "--master-url", "https://example.test", "start"},
		{"--dashboard-tls-cert", "cert", "--dashboard-tls-key", "key", "--smokeping-config", "unused", "--check"},
	} {
		if err := run(args); err == nil || !strings.Contains(strings.ToLower(err.Error()), "tls") {
			t.Errorf("arguments %q: expected TLS error, got %v", args, err)
		}
	}
}
