package smokeping

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCurlTimeoutAllowsMultipleURLs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "curl")
	script := `#!/bin/sh
sleep 2.2
printf 'Time: 0.9 DNS time: 0.1 Redirect time: 0.0\n'
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := CurlProbe{Name: "http", Command: path, Host: "example.com", Count: 1, Interval: time.Second,
		Options: CurlOptions{URLFormat: "http://%host%/1 http://%host%/2 http://%host%/3", Timeout: 1}}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	msg, err := p.Once(ctx)
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
		t.Fatalf("multi-URL measurement was interrupted: %#v, %v", msg, err)
	}
}
