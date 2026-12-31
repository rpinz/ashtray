package smokeping

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCurlInheritedPipeIsBounded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "curl")
	marker := filepath.Join(dir, "done")
	t.Setenv("CURL_PIPE_TEST_DONE", marker)
	script := "#!/bin/sh\n(sleep 2; echo done > \"$CURL_PIPE_TEST_DONE\") &\necho 'Time: 0.5 DNS time: 0.1 Redirect time: 0.0'\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := CurlProbe{Name: "http", Command: path, Host: "example.com", Count: 1, Interval: time.Second,
		Options: CurlOptions{URLFormat: "http://%host%/", Timeout: 5}}
	start := time.Now()
	msg, err := p.Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(1) || time.Since(start) > 1900*time.Millisecond {
		t.Errorf("inherited pipe result = %#v, error = %v, duration = %s", msg, err, time.Since(start))
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("background child did not finish")
}
