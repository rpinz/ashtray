package smokeping

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCurlProbeTimingAndFailure(t *testing.T) {
	dir := t.TempDir()
	command := filepath.Join(dir, "curl")
	script := `#!/bin/sh
printf 'wanted\nTime: 0.500000 DNS time: 0.100000 Redirect time: 0.050000\n'
exit "$CURL_STATUS"
`
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := CurlProbe{Name: "curl", Command: command, Host: "example.net", Count: 3, Interval: time.Second,
		Options: CurlOptions{URLFormat: "http://%host%/", Timeout: 10, Expect: "wanted", IncludeRedirects: true}}
	t.Setenv("CURL_STATUS", "0")
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	row := msg.Data[0]
	if row["loss"] != float64(0) || row["median"].(float64) < 449.999 || row["median"].(float64) > 450.001 {
		t.Fatalf("unexpected curl measurement: %#v", row)
	}
	t.Setenv("CURL_STATUS", "1")
	msg, err = p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != float64(0) {
		t.Fatalf("nonzero status with timing should count by default: %#v %v", msg, err)
	}
	p.Options.RequireSuccess = true
	msg, err = p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != float64(1) {
		t.Fatalf("require_zero_status should count failure as loss: %#v %v", msg, err)
	}
	p.Options.RequireSuccess = false
	p.Options.Expect = "missing"
	msg, err = p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != float64(1) {
		t.Fatalf("missing expected content should count as loss: %#v %v", msg, err)
	}
}

func TestCurlConfigInheritanceAndValidation(t *testing.T) {
	config := strings.Replace(minimalConfig, "+ FPing\nbinary = /usr/bin/fping", "+ Curl\nstep = 60\npings = 4", 1)
	config = strings.Replace(config, "probe = FPing", "probe = Curl\nurlformat = http://%host%/\ntimeout = 5\nfollow_redirects = yes\nexpect = healthy", 1)
	config = strings.Replace(config, "++ router\nhost = router.example.net\nmenu", "++ router\nhost = router.example.net\nfollow_redirects = no\nmenu", 1)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Probes["Curl"].Binary != "/usr/bin/curl" || cfg.Probes["Curl"].Pings != 4 ||
		cfg.Targets[0].Curl.Follow || !cfg.Targets[1].Curl.Follow ||
		cfg.Targets[0].Curl.URLFormat != "http://%host%/" || cfg.Targets[0].Curl.Timeout != 5 ||
		cfg.Targets[0].Curl.Expect != "healthy" {
		t.Fatalf("unexpected Curl config: %#v", cfg)
	}
	for _, invalid := range []string{
		strings.Replace(config, "urlformat = http://%host%/\n", "", 1),
		strings.Replace(config, "urlformat = http://%host%/", "urlformat = -Kconfig", 1),
		strings.Replace(config, "follow_redirects = yes", "follow_redirects = true", 1),
		strings.Replace(config, "timeout = 5", "timeout = -1", 1),
		strings.Replace(config, "pings = 4", "extraargs = -k", 1),
	} {
		if _, err := Parse(strings.NewReader(invalid)); err == nil {
			t.Errorf("accepted invalid Curl config: %s", invalid)
		}
	}
}

func TestCurlProbeRealHTTP(t *testing.T) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl unavailable")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/healthy", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("service-is-ready"))
	}))
	defer server.Close()
	t.Setenv("NO_PROXY", "127.0.0.1")
	t.Setenv("no_proxy", "127.0.0.1")
	host := strings.TrimPrefix(server.URL, "http://")
	p := CurlProbe{Name: "curl", Command: curl, Host: host, Count: 3, Interval: time.Second,
		Options: CurlOptions{URLFormat: "http://%host%/redirect", Timeout: 5, Follow: true, Expect: "service-is-ready", RequireSuccess: true}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	msg, err := p.Once(ctx)
	if err != nil || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] == nil {
		t.Fatalf("real curl response: %#v %v", msg, err)
	}
	p.Options.Follow = false
	msg, err = p.Once(ctx)
	if err != nil || msg.Data[0]["loss"] != float64(1) {
		t.Fatalf("redirect without following: %#v %v", msg, err)
	}
}

func TestCurlProbeTLSAndOutputLimit(t *testing.T) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl unavailable")
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ready"))
	}))
	defer server.Close()
	t.Setenv("NO_PROXY", "127.0.0.1")
	t.Setenv("no_proxy", "127.0.0.1")
	p := CurlProbe{Name: "curl", Command: curl, Host: strings.TrimPrefix(server.URL, "https://"), Count: 1, Interval: time.Second,
		Options: CurlOptions{URLFormat: "https://%host%/", Timeout: 5, RequireSuccess: true, Expect: "ready"}}
	msg, err := p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != float64(1) {
		t.Fatalf("untrusted TLS certificate: %#v %v", msg, err)
	}
	p.Options.Insecure = true
	msg, err = p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != float64(0) {
		t.Fatalf("insecure TLS option: %#v %v", msg, err)
	}
	var output boundedOutput
	if _, err := output.Write(bytes.Repeat([]byte{'x'}, (16<<20)+1)); err == nil || !output.overflow {
		t.Fatal("oversized Curl response accepted")
	}
}

func TestBoundedProbeOutputStream(t *testing.T) {
	var output boundedOutput
	reader := struct{ io.Reader }{strings.NewReader(strings.Repeat("x", (16<<20)+1))}
	if _, err := io.Copy(&output, reader); err == nil || !output.overflow {
		t.Fatal("oversized streamed probe output accepted")
	}
}
