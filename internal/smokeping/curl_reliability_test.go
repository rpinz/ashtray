package smokeping

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCurlTimeoutContinuesAndCancellation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "curl")
	script := `#!/bin/sh
if [ ! -f "$CURL_TEST_MARKER" ]; then
  : > "$CURL_TEST_MARKER"
  exec sleep 30
fi
echo 'Time: 0.500000 DNS time: 0.100000 Redirect time: 0.000000'
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "marker")
	t.Setenv("CURL_TEST_MARKER", marker)
	p := CurlProbe{Name: "http", Command: path, Host: "example.com", Count: 2, Interval: time.Second,
		Options: CurlOptions{URLFormat: "http://%host%/", Timeout: 1}}
	start := time.Now()
	msg, err := p.Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != 0.5 || time.Since(start) > 5*time.Second {
		t.Fatalf("timeout must count as one loss and continue: %#v, %v", msg, err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start = time.Now()
	if _, err := p.Once(ctx); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatalf("cancellation took %s, error = %v", time.Since(start), err)
	}
}

func TestCurlOversizedResponseIsLoss(t *testing.T) {
	for _, redirect := range []string{"", " >&2"} {
		t.Run(redirect, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "curl")
			if err := os.WriteFile(path, []byte("#!/bin/sh\nhead -c 17000000 /dev/zero"+redirect+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			writer := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(writer)
			p := CurlProbe{Name: "http", Command: path, Host: "example.com", Count: 1, Interval: time.Second,
				Options: CurlOptions{URLFormat: "http://%host%/", Timeout: 5}}
			msg, err := p.Once(context.Background())
			if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(1) ||
				!strings.Contains(logs.String(), "output exceeds 16 MiB") {
				t.Fatalf("oversized response: %#v, %v, logs %s", msg, err, logs.String())
			}
		})
	}
}

func TestCurlErrorDiagnosticIsBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "curl")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nhead -c 5000 /dev/zero | tr '\\000' x >&2\nexit 22\n"), 0700); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	writer := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(writer)
	p := CurlProbe{Name: "http", Command: path, Host: "example.com", Count: 1, Interval: time.Second,
		Options: CurlOptions{URLFormat: "http://%host%/", Timeout: 5, RequireSuccess: true}}
	msg, err := p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != float64(1) ||
		!strings.Contains(logs.String(), strings.Repeat("x", 4096)+"...") ||
		strings.Contains(logs.String(), strings.Repeat("x", 4097)) {
		t.Fatalf("curl diagnostic: %#v, %v, %s", msg, err, logs.String())
	}
}
