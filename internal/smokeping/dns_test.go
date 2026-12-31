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

func TestDNSProbe(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dig")
	script := `#!/bin/sh
if [ "$1" != "@ns.example" ] || [ "$2" != "www.example" ]; then exit 3; fi
n=0
if [ -f "$DIG_COUNT" ]; then read -r n < "$DIG_COUNT"; fi
n=$((n+1))
echo "$n" > "$DIG_COUNT"
case "$n" in
1) echo ';; Query time: 4 msec' ;;
2) echo ';; Query time: 1 msec' ;;
3) echo 'query failed' >&2; exit 1 ;;
4) echo ';; Query time: 9 msec' ;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DIG_COUNT", filepath.Join(dir, "count"))
	p := DNSProbe{Name: "dns", Command: path, Host: "resolver", Lookup: "www.example", Server: "ns.example", Count: 4, Interval: time.Second}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	row := msg.Data[0]
	if msg.Type != "fping" || row["host"] != "resolver" || row["loss"] != .25 || row["median"] != float64(4) ||
		row["min"] != float64(1) || row["max"] != float64(9) || row["last"] != float64(9) {
		t.Fatalf("unexpected DNS result: %#v", msg)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Once(ctx); err != context.Canceled {
		t.Fatalf("cancelled probe: %v", err)
	}
}

func TestDNSAttemptFailures(t *testing.T) {
	tests := []struct {
		name, script, diagnostic string
		loss                     float64
	}{
		{"timeout", `echo 'query time: 2 msec'; exec sleep 5`, "timed out", 1},
		{"missing time", `echo 'not a query time'`, "no query time", 1},
		{"noisy stdout", `head -c 17000000 /dev/zero`, "output exceeds 16 MiB", 1},
		{"noisy stderr", `head -c 17000000 /dev/zero >&2`, "output exceeds 16 MiB", 1},
		{"exit with time", `echo 'query time: 2 msec'; echo 'resolver error' >&2; exit 2`, "resolver error", 0},
		{"exit without time", `echo 'resolver error' >&2; exit 2`, "resolver error", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "dig")
			if err := os.WriteFile(path, []byte("#!/bin/sh\n"+tt.script+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			writer := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(writer)
			p := DNSProbe{Name: "dns", Command: path, Host: "resolver", Lookup: "www.example", Server: "ns.example", Count: 1, Interval: time.Second}
			timeout := 3 * time.Second
			if tt.name == "timeout" {
				timeout = 100 * time.Millisecond
			}
			msg, err := p.once(context.Background(), timeout)
			if err != nil || msg.Data[0]["loss"] != tt.loss {
				t.Fatalf("result = %#v, error = %v", msg, err)
			}
			if !strings.Contains(logs.String(), tt.diagnostic) || !strings.Contains(logs.String(), "attempt 1") {
				t.Fatalf("missing diagnostic %q: %s", tt.diagnostic, logs.String())
			}
		})
	}
}

func TestDNSTimeoutContinuesAndCancellation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dig")
	script := `#!/bin/sh
if [ ! -f "$DIG_COUNT" ]; then
  echo first > "$DIG_COUNT"
  exec sleep 5
fi
echo 'Query time: 7 msec'
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DIG_COUNT", filepath.Join(dir, "count"))
	p := DNSProbe{Name: "dns", Command: path, Host: "resolver", Lookup: "www.example", Server: "ns.example", Count: 2, Interval: time.Second}
	msg, err := p.once(context.Background(), 200*time.Millisecond)
	if err != nil || msg.Data[0]["loss"] != 0.5 || msg.Data[0]["median"] != float64(7) {
		t.Fatalf("timeout must count as one loss: %#v, %v", msg, err)
	}
	if err := os.Remove(filepath.Join(dir, "count")); err != nil {
		t.Fatal(err)
	}
	p.Timeout = time.Second
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(100*time.Millisecond, cancel)
	defer timer.Stop()
	defer cancel()
	start := time.Now()
	_, err = p.Once(ctx)
	if !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
		t.Fatalf("cancellation took %s, error = %v", time.Since(start), err)
	}
	if err := os.Remove(filepath.Join(dir, "count")); err != nil {
		t.Fatal(err)
	}
	deadlineCtx, deadlineCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer deadlineCancel()
	if _, err := p.Once(deadlineCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("parent deadline error = %v", err)
	}
}

func TestDNSStderrDiagnosticIsTruncated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dig")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nhead -c 5000 /dev/zero | tr '\\000' x >&2\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	writer := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(writer)
	p := DNSProbe{Name: "dns", Command: path, Host: "resolver", Lookup: "www.example", Server: "ns.example", Count: 1, Interval: time.Second}
	if _, err := p.Once(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), strings.Repeat("x", 4096)+"...") || strings.Contains(logs.String(), strings.Repeat("x", 4097)) {
		t.Fatalf("stderr diagnostic was not truncated")
	}
}

func TestDNSInheritedPipeIsBounded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dig")
	marker := filepath.Join(dir, "done")
	t.Setenv("DIG_DONE", marker)
	script := "#!/bin/sh\n(sleep 2; echo done > \"$DIG_DONE\") &\necho 'query time: 1 msec'\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := DNSProbe{Name: "dns", Command: path, Host: "resolver", Lookup: "www.example", Server: "ns.example", Count: 1, Interval: time.Second}
	start := time.Now()
	msg, err := p.once(context.Background(), 5*time.Second)
	if err != nil || msg.Data[0]["loss"] != float64(1) || time.Since(start) > 1900*time.Millisecond {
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

func TestDNSMalformedAndLaunchErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dig")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 'query time: 1.2.3 msec'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p := DNSProbe{Name: "dns", Command: path, Host: "resolver", Lookup: "www.example", Server: "ns.example", Count: 1, Interval: time.Second}
	if _, err := p.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "invalid dig query time") {
		t.Fatalf("malformed time error = %v", err)
	}
	p.Command = filepath.Join(dir, "missing")
	if _, err := p.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "dig failed") {
		t.Fatalf("launch error = %v", err)
	}
}

func TestDNSConfigInheritanceAndValidation(t *testing.T) {
	config := strings.Replace(minimalConfig, "+ FPing\nbinary = /usr/bin/fping", "+ DNS\nbinary = /usr/bin/dig\nstep = 60\npings = 4", 1)
	config = strings.Replace(config, "probe = FPing", "probe = DNS\nlookup = www.example.net\nserver = ns.example.net", 1)
	config = strings.Replace(config, "++ router\nhost = router.example.net\nmenu", "++ router\nhost = router.example.net\nlookup = other.example.net\nmenu", 1)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Probes["DNS"].Step != 60 || cfg.Probes["DNS"].Pings != 4 ||
		cfg.Targets[0].Lookup != "other.example.net" || cfg.Targets[0].Server != "ns.example.net" ||
		cfg.Targets[1].Lookup != "www.example.net" {
		t.Fatalf("unexpected DNS config: %#v", cfg)
	}
	for _, invalid := range []string{
		strings.Replace(config, "lookup = www.example.net", "lookup = +short", 1),
		strings.Replace(config, "pings = 4", "blazemode = true", 1),
		strings.Replace(config, "probe = DNS", "probe = FPing", 1),
	} {
		if _, err := Parse(strings.NewReader(invalid)); err == nil {
			t.Errorf("accepted invalid config: %s", invalid)
		}
	}
}

func TestDNSTimeoutConfig(t *testing.T) {
	config := strings.Replace(minimalConfig, "+ FPing\nbinary = /usr/bin/fping", "+ DNS\nbinary = /usr/bin/dig", 1)
	config = strings.Replace(config, "probe = FPing", "probe = DNS\ntimeout = 2.5", 1)
	config = strings.Replace(config, "+ site1\n", "+ site1\ntimeout = 1\n", 1)
	config = strings.Replace(config, "++ router\nhost = router.example.net\nmenu", "++ router\ntimeout = .001\nhost = router.example.net\nmenu", 1)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []time.Duration{time.Millisecond, time.Second, 2500 * time.Millisecond} {
		if got := cfg.Targets[i].DNSTimeout; got != want {
			t.Errorf("target %s timeout = %s, want %s", cfg.Targets[i].Path, got, want)
		}
	}
	for _, tt := range []struct {
		value string
		valid bool
	}{
		{"0.001", true}, {"300", true}, {"0", false}, {"0.0009", false},
		{"300.001", false}, {"-1", false}, {"NaN", false}, {"Inf", false},
		{"1e2", false}, {"garbage", false}, {"999999999999999999999999999999", false},
	} {
		t.Run(tt.value, func(t *testing.T) {
			input := strings.Replace(config, "timeout = 2.5", "timeout = "+tt.value, 1)
			_, err := Parse(strings.NewReader(input))
			if (err == nil) != tt.valid {
				t.Fatalf("timeout %q: %v", tt.value, err)
			}
		})
	}
	defaultConfig := strings.ReplaceAll(config, "timeout = 2.5\n", "")
	defaultConfig = strings.ReplaceAll(defaultConfig, "timeout = 1\n", "")
	defaultConfig = strings.ReplaceAll(defaultConfig, "timeout = .001\n", "")
	cfg, err = Parse(strings.NewReader(defaultConfig))
	if err != nil || cfg.Targets[0].DNSTimeout != 20*time.Second {
		t.Fatalf("default DNS timeout: %#v, %v", cfg.Targets, err)
	}
}

func TestDNSConfiguredTimeout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "dig")
	script := `#!/bin/sh
if [ ! -f "$DIG_COUNT" ]; then
  echo first > "$DIG_COUNT"
  exec sleep 5
fi
echo 'Query time: 7 msec'
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DIG_COUNT", filepath.Join(dir, "count"))
	p := DNSProbe{Name: "dns", Command: path, Host: "resolver", Lookup: "www.example", Server: "ns.example", Count: 2, Interval: time.Second, Timeout: 100 * time.Millisecond}
	start := time.Now()
	msg, err := p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != 0.5 || msg.Data[0]["median"] != float64(7) || time.Since(start) > 2*time.Second {
		t.Fatalf("configured timeout result = %#v, error = %v, duration = %s", msg, err, time.Since(start))
	}
	for _, timeout := range []time.Duration{-time.Second, time.Microsecond, 301 * time.Second} {
		p.Timeout = timeout
		if _, err := p.Once(context.Background()); err == nil {
			t.Errorf("accepted invalid runtime timeout %s", timeout)
		}
	}
}
