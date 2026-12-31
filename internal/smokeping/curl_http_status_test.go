package smokeping

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestCurlHTTPErrorOption(t *testing.T) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl unavailable")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/failed" {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ready"))
	}))
	defer server.Close()
	t.Setenv("NO_PROXY", "127.0.0.1")
	t.Setenv("no_proxy", "127.0.0.1")
	for _, tc := range []struct {
		path string
		fail bool
		loss float64
	}{
		{"/", true, 0},
		{"/failed", true, 1},
		{"/failed", false, 0},
		{"/failed " + server.URL + "/", true, 1},
	} {
		t.Run(fmt.Sprintf("%s-%t", tc.path, tc.fail), func(t *testing.T) {
			p := CurlProbe{Name: "http", Command: curl, Host: "local", Count: 1, Interval: time.Second,
				Options: CurlOptions{URLFormat: server.URL + tc.path, Timeout: 5, FailOnHTTPError: tc.fail}}
			msg, err := p.Once(context.Background())
			if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != tc.loss {
				t.Fatalf("got %+v, %v; want loss %v", msg, err, tc.loss)
			}
		})
	}
}

func TestCurlHTTPErrorConfig(t *testing.T) {
	config := strings.Replace(minimalConfig, "+ FPing\nbinary = /usr/bin/fping", "+ Curl\nbinary = /usr/bin/curl", 1)
	config = strings.Replace(config, "probe = FPing", "probe = Curl\nurlformat = https://%host%/\nfail_on_http_error = yes", 1)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil || len(cfg.Targets) == 0 || !cfg.Targets[0].Curl.FailOnHTTPError {
		t.Fatalf("HTTP status option: %+v, %v", cfg.Targets, err)
	}
	for _, invalid := range []string{
		strings.Replace(config, "fail_on_http_error = yes", "fail_on_http_error = true", 1),
		strings.Replace(config, "https://%host%/", "file:///tmp/test", 1),
	} {
		if _, err := Parse(strings.NewReader(invalid)); err == nil {
			t.Errorf("accepted invalid HTTP option: %s", invalid)
		}
	}
}
