package smokeping

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestFetchPerlSenderConfig(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodPost || r.ParseMultipartForm(1<<20) != nil ||
			r.FormValue("slave") != "agent1" || r.FormValue("protocol") != "2" ||
			r.FormValue("config_time") != "0" || r.FormValue("data") != "" ||
			r.FormValue("key") != configWireKey("") {
			t.Error("invalid Perl bootstrap request")
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/smokeping-config")
		w.Header().Set("Protocol", "2")
		w.Header().Set("Key", configWireKey(perlSenderFixture))
		_, _ = w.Write([]byte(perlSenderFixture))
	}))
	defer server.Close()
	cfg, err := fetchPerlSenderConfig(context.Background(), server.Client(), server.URL, "agent1", secret)
	if err != nil || cfg.Generation != 100 || len(cfg.Assignments) != 2 {
		t.Fatalf("authenticated bootstrap failed: %v", err)
	}
	if _, err := FetchPerlSenderConfig(context.Background(), server.URL, "agent1", secret); err == nil {
		t.Fatal("accepted an untrusted TLS certificate")
	}
	if requests.Load() != 1 {
		t.Fatal("untrusted TLS connection reached the handler")
	}
	for _, invalid := range []string{"http://example.test", "https://user:pass@example.test", "https://example.test/?secret=x", "https://example.test/#fragment"} {
		if _, err := FetchPerlSenderConfig(context.Background(), invalid, "agent1", secret); err == nil {
			t.Fatal("accepted an insecure bootstrap URL")
		}
	}
	if _, err := FetchPerlSenderConfig(context.Background(), server.URL, "../agent", secret); err == nil {
		t.Fatal("accepted an invalid sender")
	}
}

func TestFetchPerlSenderConfigRejectsResponses(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		mode string
		want string
	}{
		{"unsigned warning", "warning", "headers"},
		{"wrong protocol", "protocol", "headers"},
		{"duplicate header", "duplicate", "headers"},
		{"wrong signature", "signature", "authentication"},
		{"unsigned malformed data", "unsigned", "authentication"},
		{"signed malformed data", "malformed", "invalid Perl configuration"},
		{"too large", "large", "oversized"},
		{"redirect", "redirect", "HTTP 302"},
		{"server error", "error", "HTTP 503"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body := perlSenderFixture
				switch tc.mode {
				case "warning":
					w.Header().Set("Content-Type", "text/plain")
					_, _ = w.Write([]byte("WARNING: private details"))
					return
				case "redirect":
					http.Redirect(w, r, "/redirected", http.StatusFound)
					return
				case "error":
					http.Error(w, "private details", http.StatusServiceUnavailable)
					return
				case "malformed", "unsigned":
					body = "malformed private details"
				case "large":
					body = strings.Repeat("x", perlConfigMaxBytes+1)
				}
				w.Header().Set("Content-Type", "application/smokeping-config")
				w.Header().Set("Protocol", "2")
				w.Header().Set("Key", configWireKey(body))
				switch tc.mode {
				case "protocol":
					w.Header().Set("Protocol", "1")
				case "duplicate":
					w.Header().Add("Key", configWireKey(body))
				case "signature", "unsigned":
					w.Header().Set("Key", strings.Repeat("0", 32))
				}
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()
			_, err := fetchPerlSenderConfig(context.Background(), server.Client(), server.URL, "agent1", secret)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private details") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestFetchPerlSenderConfigUpdate(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("fixture-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body, contentType, errorText string
		wantGeneration                     int64
	}{
		{"new", strings.Replace(perlSenderFixture, "'__last' => 100", "'__last' => 101", 1), "application/smokeping-config", "", 101},
		{"same", perlSenderFixture, "application/smokeping-config", "stale", 0},
		{"older", strings.Replace(perlSenderFixture, "'__last' => 100", "'__last' => 99", 1), "application/smokeping-config", "stale", 0},
		{"no change", "OK\n", "text/plain", "", 0},
		{"warning", "WARNING: private details", "text/plain", "no-change", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseMultipartForm(1 << 20); err != nil || r.FormValue("config_time") != "100" ||
					r.FormValue("data") != "" || r.FormValue("key") != configWireKey("") {
					t.Error("refresh did not send an authenticated empty-data request")
				}
				w.Header().Set("Content-Type", tc.contentType)
				if tc.contentType == "application/smokeping-config" {
					w.Header().Set("Protocol", "2")
					w.Header().Set("Key", configWireKey(tc.body))
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			result, err := fetchPerlSenderUpdate(context.Background(), server.Client(), server.URL, "agent1", secret, 100)
			if tc.errorText != "" {
				if err == nil || !strings.Contains(err.Error(), tc.errorText) || strings.Contains(err.Error(), "private details") {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err != nil || (result == nil) != (tc.wantGeneration == 0) ||
				result != nil && result.Generation != tc.wantGeneration {
				t.Fatalf("unexpected update: %+v %v", result, err)
			}
		})
	}
}
