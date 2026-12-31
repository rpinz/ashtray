package app

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestDashboardAuthWithDynamicRegistration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth")
	if err := os.WriteFile(path, []byte("operator:password\n"), 0600); err != nil {
		t.Fatal(err)
	}

	sum := md5.Sum([]byte("registration-secret"))
	cfg := Config{
		Limit: 5, DashboardOutput: "vodka", DashboardAuthFile: path,
		SmokeTargets:    map[string]smokeping.SlaveTarget{"p": {Path: "site/router", Host: "DYNAMIC", Pings: 3}},
		SmokeDynamicDir: dir, AllowLegacyDynamicRegistration: true,
		SmokeDynamicTargets: map[string]string{"site/router": base64.RawStdEncoding.EncodeToString(sum[:])},
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("shutdown: %v", err)
		}
	}()
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatalf("runtime startup: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("runtime readiness timed out")
	}
	client := &http.Client{Timeout: 2 * time.Second}
	defer client.CloseIdleConnections()
	base := "http://" + listener.Addr().String()
	for _, tc := range []struct {
		path, user, password string
		status               int
	}{
		{"/healthz", "", "", http.StatusOK},
		{"/readyz", "", "", http.StatusUnauthorized},
		{"/", "", "", http.StatusUnauthorized},
		{"/static/htmx.min.js", "", "", http.StatusUnauthorized},
		{"/readyz", "operator", "password", http.StatusOK},
		{"/", "operator", "password", http.StatusOK},
		{"/?target=site.router&secret=" + url.QueryEscape("registration-secret"), "", "", http.StatusOK},
		{"/?target=site.router&secret=wrong", "", "", http.StatusNotFound},
	} {
		request, _ := http.NewRequest(http.MethodGet, base+tc.path, nil)
		if tc.user != "" {
			request.SetBasicAuth(tc.user, tc.password)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != tc.status {
			t.Errorf("%s: got %d, want %d", tc.path, response.StatusCode, tc.status)
		}
	}
	request, err := http.NewRequest(http.MethodPost, base+"/healthz", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /healthz: got %d, want %d", response.StatusCode, http.StatusMethodNotAllowed)
	}
}
