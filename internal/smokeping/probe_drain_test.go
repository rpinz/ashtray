package smokeping

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProbeNonzeroExitWithInheritedPipe(t *testing.T) {
	for _, kind := range []string{"dns", "curl"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			command := filepath.Join(dir, kind)
			marker := filepath.Join(dir, "done")
			t.Setenv("PROBE_DRAIN_DONE", marker)
			output := "query time: 1 msec"
			if kind == "curl" {
				output = "Time: 0.500000 DNS time: 0.100000 Redirect time: 0.000000"
			}

			script := "#!/bin/sh\n(sleep 2; : > \"$PROBE_DRAIN_DONE\") &\nprintf '%s\\n' '" + output + "'\nexit 2\n"
			if err := os.WriteFile(command, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			var loss any
			if kind == "dns" {
				p := DNSProbe{Name: "dns", Command: command, Host: "resolver", Lookup: "example.com", Server: "127.0.0.1", Count: 1, Interval: time.Second}
				msg, err := p.Once(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				loss = msg.Data[0]["loss"]
			} else {
				p := CurlProbe{Name: "http", Command: command, Host: "example.com", Count: 1, Interval: time.Second,
					Options: CurlOptions{URLFormat: "http://%host%/", Timeout: 5}}
				msg, err := p.Once(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				loss = msg.Data[0]["loss"]
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				if _, err := os.Stat(marker); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("background child did not finish")
				}
				time.Sleep(20 * time.Millisecond)
			}
			if loss != float64(1) {
				t.Fatalf("incomplete output must be loss, got %v", loss)
			}
		})
	}
}

func TestCurlExcessOutputStopsProcessWithoutDeadline(t *testing.T) {
	command := filepath.Join(t.TempDir(), "curl")
	script := "#!/bin/sh\nhead -c 17000000 /dev/zero\nexec sleep 10\n"
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := CurlProbe{Name: "http", Command: command, Host: "example.com", Count: 1, Interval: time.Second,
		Options: CurlOptions{URLFormat: "http://%host%/", Timeout: 0}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	msg, err := p.Once(ctx)
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(1) || time.Since(start) > 3*time.Second {
		t.Fatalf("oversized output result %#v, error %v, duration %s", msg, err, time.Since(start))
	}
}
