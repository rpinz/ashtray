package smokeping

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"
	"time"
)

func TestAnotherCurlRealHTTP(t *testing.T) {
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl unavailable")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, "response body")
	}))
	defer server.Close()
	p := CurlProbe{Name: "test", Command: curl, Host: "local", Count: 2, Interval: time.Second,
		Options: CurlOptions{URLFormat: server.URL, Timeout: 2, Another: true, WriteOut: "time_total"}}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if msg.Data[0]["loss"] != float64(0) {
		t.Fatalf("real curl returned loss: %v", msg.Data[0])
	}
}
