package smokeping

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestCurlErrorLogOmitsProgress(t *testing.T) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl unavailable")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	t.Setenv("NO_PROXY", "127.0.0.1")
	t.Setenv("no_proxy", "127.0.0.1")
	var logs bytes.Buffer
	writer := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(writer)
	p := CurlProbe{Name: "http", Command: curl, Host: "local", Count: 1, Interval: time.Second,
		Options: CurlOptions{URLFormat: server.URL, Timeout: 5, FailOnHTTPError: true}}
	msg, err := p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != float64(1) ||
		!strings.Contains(logs.String(), "503") || strings.Contains(logs.String(), "% Total") {
		t.Fatalf("HTTP diagnostic: %#v, %v, %s", msg, err, logs.String())
	}
}
