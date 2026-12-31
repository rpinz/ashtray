package web

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/incidenttrace"
)

func TestIncidentHistoryCancellationAndFailure(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "trace")
	marker := filepath.Join(dir, "started")
	script := `#!/bin/sh
for last in "$@"; do :; done
case "$last" in
  192.0.2.1) echo started > '` + marker + `'; exec sleep 30 ;;
  *) echo secret-subprocess-output >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	manager, err := incidenttrace.New(incidenttrace.Config{
		Executable: exe, Targets: map[string]string{"cancelled-router": "192.0.2.1", "failed-router": "192.0.2.2"},
		Timeout: 5 * time.Second, DNSTimeout: time.Second, Cooldown: time.Minute,
		Concurrent: 1, History: 2, Hops: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelled, err := manager.Capture(ctx, "cancelled-router", incidenttrace.Incident)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake traceroute did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case result := <-cancelled:
		if result.Error != "capture timed out or cancelled" {
			t.Fatalf("cancelled result: %+v", result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not finish")
	}
	failed, err := manager.Capture(context.Background(), "failed-router", incidenttrace.Incident)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-failed:
		if result.Error != "traceroute failed" {
			t.Fatalf("failed result: %+v", result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("fake traceroute did not finish")
	}
	auth := &DashboardAuth{user: sha256.Sum256([]byte("viewer")), password: sha256.Sum256([]byte("secret"))}
	dashboard, err := NewDashboard(1)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := WithIncidentTraceHistory(dashboard.Handler(), auth, "edge", manager)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, incidentHistoryPath, nil))
	if response.Code != http.StatusUnauthorized || strings.Contains(response.Body.String(), "router") ||
		strings.Contains(response.Body.String(), "192.0.2.") {
		t.Fatalf("unauthorized topology leak: %d %s", response.Code, response.Body)
	}
	req := httptest.NewRequest(http.MethodGet, incidentHistoryPath, nil)
	req.SetBasicAuth("viewer", "secret")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	body := response.Body.String()
	for _, text := range []string{"cancelled-router", "capture timed out or cancelled", "192.0.2.1", "failed-router", "traceroute failed", "192.0.2.2"} {
		if !strings.Contains(body, text) {
			t.Errorf("missing %q in %s", text, body)
		}
	}
	if response.Code != http.StatusOK || strings.Contains(body, "secret-subprocess-output") ||
		strings.Contains(body, "Comparison with previous healthy capture") {
		t.Fatalf("invalid error history: %d %s", response.Code, body)
	}
}
