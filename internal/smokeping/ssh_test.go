package smokeping

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSSHConfig(t *testing.T) {
	input := strings.Replace(minimalConfig, "+ FPing\nbinary = /usr/bin/fping", "+ SSH\nbinary = /usr/bin/ssh-keyscan", 1)
	input = strings.Replace(input, "binary = /usr/bin/ssh-keyscan", "binary = /usr/bin/ssh-keyscan\ninit_host = localhost", 1)
	input = strings.Replace(input, "probe = FPing", "probe = SSH\nkeytype = ecdsa\nssh_af = 6\nport = 2222", 1)
	input = strings.Replace(input, "++ router\nhost = router.example.net\nmenu", "++ router\nhost = router.example.net\nssh_af = 0\nmenu", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Probes["SSH"].SSHInitHost != "localhost" ||
		cfg.Targets[0].SSH.KeyType != "ecdsa" || cfg.Targets[0].SSH.AddressFamily != "0" ||
		cfg.Targets[0].SSH.Port != 2222 || cfg.Targets[1].SSH.AddressFamily != "6" {
		t.Fatalf("incorrect SSH inheritance: %+v", cfg.Targets)
	}
	for _, invalid := range []string{
		strings.Replace(input, "keytype = ecdsa", "keytype = invalid", 1),
		strings.Replace(input, "ssh_af = 6", "ssh_af = 5", 1),
		strings.Replace(input, "port = 2222", "port = 0", 1),
		strings.Replace(input, "init_host = localhost", "init_host = localhost;bad", 1),
		strings.Replace(input, "probe = SSH", "probe = FPing", 1),
	} {
		if _, err := Parse(strings.NewReader(invalid)); err == nil {
			t.Errorf("accepted invalid SSH configuration: %s", invalid)
		}
	}
	defaults, err := parseSSHOptions(nil)
	if err != nil || defaults.KeyType != "rsa" || defaults.Port != 22 || defaults.AddressFamily != "0" {
		t.Fatalf("incorrect SSH defaults: %+v %v", defaults, err)
	}
}

func TestSSHProbe(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ssh-keyscan")
	script := `#!/bin/sh
[ "$*" = "-t ecdsa -p 2222 -4 example.org" ] || exit 3
n=0
if [ -f "$KEYSCAN_COUNT" ]; then read -r n < "$KEYSCAN_COUNT"; fi
n=$((n+1))
echo "$n" > "$KEYSCAN_COUNT"
case "$n" in
1) printf '# example.org SSH-2.0-test\n' >&2 ;;
2) printf '# example.org SSH-2.0-test\n' ;;
3) exit 1 ;;
4) printf '# example.org SSH-2.0-test' ;;
esac
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KEYSCAN_COUNT", filepath.Join(dir, "count"))
	p := SSHProbe{Name: "ssh", Command: path, Host: "example.org", Count: 4, Interval: time.Second,
		Options: SSHOptions{KeyType: "ecdsa", Port: 2222, AddressFamily: "4"}}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if msg.Data[0]["loss"] != float64(1.0/4) || len(msg.Data[0]["data"].([]float64)) != 3 {
		t.Fatalf("unexpected SSH result: %+v", msg.Data)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Once(ctx); err != context.Canceled {
		t.Fatalf("cancelled SSH probe: %v", err)
	}
}

func TestSSHInitHost(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ssh-keyscan")
	script := `#!/bin/sh
[ "$*" = "-t rsa,ecdsa,ed25519 127.0.0.1" ] || exit 3
printf '# localhost SSH-2.0-test\n' >&2
exit 1
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := SSHProbe{Command: path, InitHost: "127.0.0.1"}
	if err := p.CheckInitHost(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.InitHost = "bad;command"
	if err := p.CheckInitHost(context.Background()); err == nil {
		t.Fatal("accepted invalid initialization host")
	}
	p.InitHost = "127.0.0.2"
	if err := p.CheckInitHost(context.Background()); err == nil {
		t.Fatal("accepted output without an SSH banner")
	}
	p.InitHost = "127.0.0.1"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.CheckInitHost(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled initialization: %v", err)
	}
}

func TestRealSSHKeyscan(t *testing.T) {
	command, err := exec.LookPath("ssh-keyscan")
	if err != nil {
		t.Skip("ssh-keyscan unavailable")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			_, _ = conn.Write([]byte("SSH-2.0-TestServer\r\n"))
			buf := make([]byte, 1024)
			_, _ = conn.Read(buf)
			conn.Close()
		}
	}()
	p := SSHProbe{Name: "ssh", Command: command, Host: "127.0.0.1", Count: 1, Interval: time.Second,
		Options: SSHOptions{KeyType: "rsa", Port: listener.Addr().(*net.TCPAddr).Port, AddressFamily: "4"}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	msg, err := p.Once(ctx)
	if err != nil || msg.Data[0]["loss"] != float64(0) {
		t.Fatalf("real ssh-keyscan result: %+v %v", msg, err)
	}
}
