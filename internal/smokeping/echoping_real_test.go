package smokeping

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestRealEchoPingHTTP(t *testing.T) {
	binary := os.Getenv("REAL_ECHOPING")
	if binary == "" {
		t.Skip("set REAL_ECHOPING to an echoping executable")
	}
	for _, mode := range []string{"EchoPingHttp", "EchoPingHttps"} {
		t.Run(mode, func(t *testing.T) { testRealEchoPingHTTP(t, binary, mode) })
	}
}

func testRealEchoPingHTTP(t *testing.T, binary, mode string) {
	t.Helper()
	requests := make(chan string, 8)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case requests <- r.URL.Path:
		default:
		}
		_, _ = w.Write([]byte("ok"))
	}))
	if mode == "EchoPingHttps" {
		server.StartTLS()
	} else {
		server.Start()
	}
	defer server.Close()
	host, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	p := EchoPingProbe{Name: "http", Command: binary, Host: host, Count: 2, Interval: time.Second,
		Options: EchoPingOptions{Mode: mode, Timeout: "5", WaitTime: "0.01", URL: "/status", Port: port}}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	msg, err := p.Once(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Data[0]["loss"] != float64(0) || len(msg.Data[0]["data"].([]float64)) != 2 {
		t.Fatalf("unexpected real echoping result: %+v", msg.Data)
	}
	for i := 0; i < 2; i++ {
		select {
		case path := <-requests:
			if path != "/status" {
				t.Fatalf("unexpected path %q", path)
			}
		case <-ctx.Done():
			t.Fatal("missing HTTP request")
		}
	}
}

func TestRealEchoPingPlugin(t *testing.T) {
	binary, plugin := os.Getenv("REAL_ECHOPING"), os.Getenv("REAL_ECHOPING_RANDOM")
	if binary == "" || plugin == "" {
		t.Skip("set REAL_ECHOPING and REAL_ECHOPING_RANDOM")
	}
	p := EchoPingProbe{Name: "plugin", Command: binary, Host: "127.0.0.1", Count: 2, Interval: time.Second,
		Options: EchoPingOptions{Mode: "EchoPingPlugin", Timeout: "5", WaitTime: "0.01", Plugin: plugin}}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	msg, err := p.Once(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Data[0]["loss"] != float64(0) || len(msg.Data[0]["data"].([]float64)) != 2 {
		t.Fatalf("unexpected real echoping plugin result: %+v", msg.Data)
	}
}
