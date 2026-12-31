package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/web"
)

func TestTimingDiagnosticConfigValidation(t *testing.T) {
	valid := `{"targets":[{"id":"site","host":"example.test","port":443,"tls":true,"addresses":["192.0.2.1"]}]}`
	if _, err := parseTimingDiagnostics([]byte(valid)); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		`{"targets":[{"id":"site","host":"example.test","port":443,"tls":true}]}`,
		`{"targets":[{"id":"site","host":"example.test","host":"other.test","port":443,"addresses":["192.0.2.1"]}]}`,
		`{"targets":[{"id":"site","host":"127.0.0.1","port":443,"extra":1}]}`,
		valid + ` {}`,
		`{"targets":[]}`,
	} {
		if _, err := parseTimingDiagnostics([]byte(invalid)); err == nil {
			t.Errorf("accepted invalid config %s", invalid)
		}
	}
}

func TestTimingDiagnosticRequiresAuthenticatedDashboard(t *testing.T) {
	t.Setenv("ASHTRAY_TIMING_DIAGNOSTICS_CONFIG", "/not-read")
	for _, tc := range []struct {
		cfg  Config
		auth *web.DashboardAuth
	}{
		{cfg: Config{DashboardOutput: "dashboard"}},
		{auth: &web.DashboardAuth{}},
	} {
		if _, err := timingDiagnosticsFromEnvironment(tc.cfg, tc.auth); err == nil {
			t.Fatal("enabled timing diagnostics require dashboard authentication and an output")
		}
	}
}

func TestTimingDiagnosticRuntimeRoute(t *testing.T) {
	writePrivate := func(name, contents string) string {
		t.Helper()
		path, err := filepath.Abs(fmt.Sprintf("timing-%d-%s.test", os.Getpid(), name))
		if err != nil {
			t.Fatal(err)
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(path) })
		if err := file.Chmod(0600); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
		if _, err := file.WriteString(contents); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		return path
	}
	authPath := writePrivate("auth", "operator:secret\n")
	configPath := writePrivate("config", `{"targets":[{"id":"local","host":"127.0.0.1","port":443,"tls":true}]}`)
	t.Setenv("ASHTRAY_TIMING_DIAGNOSTICS_CONFIG", configPath)
	cfg := Config{Limit: 5, DashboardOutput: "vodka", DashboardAuthFile: authPath,
		SmokeTargets: map[string]smokeping.SlaveTarget{"p": {Path: "local", Host: "127.0.0.1", Pings: 1}}}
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
	for _, tc := range []struct {
		path, user string
		status     int
		contains   string
	}{
		{"/diagnostics/timing", "", http.StatusUnauthorized, ""},
		{"/diagnostics/timing", "operator", http.StatusOK, "Configured destination"},
		{"/", "operator", http.StatusOK, "/diagnostics/timing"},
	} {
		req, err := http.NewRequest(http.MethodGet, "http://"+listener.Addr().String()+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tc.user != "" {
			req.SetBasicAuth(tc.user, "secret")
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil || response.StatusCode != tc.status || !strings.Contains(string(body), tc.contains) {
			t.Fatalf("%s: status=%d body=%s err=%v", tc.path, response.StatusCode, body, err)
		}
	}
}
