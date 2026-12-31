package web

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNginxDashboardHeaders(t *testing.T) {
	binary := os.Getenv("NGINX_BIN")
	if binary == "" {
		t.Skip("set NGINX_BIN to test the isolated nginx configuration")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path == "/error" {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	headers, err := filepath.Abs("../../packaging/nginx/headers.conf")
	if err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`worker_processes 1;
error_log %s/error.log;
pid %s/nginx.pid;
events { worker_connections 32; }
http {
  access_log off;
  client_body_temp_path %s/client;
  proxy_temp_path %s/proxy;
  fastcgi_temp_path %s/fastcgi;
  uwsgi_temp_path %s/uwsgi;
  scgi_temp_path %s/scgi;
  server {
    listen 127.0.0.1:%d;
    include %s;
    location / { proxy_pass %s; }
    location /child { include %s; add_header X-Test child always; proxy_pass %s; }
    location = /denied { return 403; }
  }
}`, dir, dir, dir, dir, dir, dir, dir, port, headers, upstream.URL, headers, upstream.URL)
	configPath := filepath.Join(dir, "nginx.conf")
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command(binary, "-t", "-p", dir, "-c", configPath).CombinedOutput(); err != nil {
		t.Fatalf("nginx configuration: %v: %s", err, output)
	}
	cmd := exec.Command(binary, "-p", dir, "-c", configPath, "-g", "daemon off;")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
	}()
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	var response *http.Response
	for i := 0; i < 50; i++ {
		response, err = client.Get(base + "/")
		if err == nil {
			response.Body.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("nginx did not become ready: %v", err)
	}
	for _, path := range []string{"/", "/child", "/error", "/denied"} {
		response, err = client.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if got := response.Header.Values("Referrer-Policy"); len(got) != 1 || got[0] != "strict-origin-when-cross-origin" {
			t.Errorf("%s: referrer policy %q", path, got)
		}
		if got := response.Header.Values("X-Content-Type-Options"); len(got) != 1 || got[0] != "nosniff" {
			t.Errorf("%s: content type options %q", path, got)
		}
		csp := response.Header.Values("Content-Security-Policy")
		if len(csp) == 0 || !strings.Contains(csp[len(csp)-1], "frame-ancestors 'self'") {
			t.Errorf("%s: missing proxy CSP: %q", path, csp)
		}
		if path != "/denied" && (len(csp) != 2 || !strings.Contains(csp[0], "frame-ancestors 'none'")) {
			t.Errorf("%s: upstream CSP was lost: %q", path, csp)
		}
	}
}
