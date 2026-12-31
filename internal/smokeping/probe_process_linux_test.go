//go:build linux

package smokeping

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestBoundedProbeCancelsOwnedProcessGroup(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "probe.sh")
	source := `#!/bin/sh
sh -c 'trap "echo child >> \"$1\"; exit 0" TERM; echo ready > "$2"; while :; do sleep 0.05; done' child "$1" "$2" &
child=$!
trap 'wait "$child"; echo parent >> "$1"; exit 0' TERM
wait "$child"
`
	if err := os.WriteFile(script, []byte(source), 0700); err != nil {
		t.Fatal(err)
	}
	control := exec.Command("/bin/sleep", "30")
	if err := control.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = control.Process.Kill()
		_ = control.Wait()
	})
	markers, ready := filepath.Join(dir, "markers"), filepath.Join(dir, "ready")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := runBoundedProbe(ctx, script, []string{markers, ready})
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("owned child did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation error: %v", err)
	}
	data, err := os.ReadFile(markers)
	if err != nil || !strings.Contains(string(data), "child\n") || !strings.Contains(string(data), "parent\n") {
		t.Fatalf("group did not terminate and reap its child: %q, %v", data, err)
	}
	if err := syscall.Kill(control.Process.Pid, 0); err != nil {
		t.Fatalf("unrelated control process was affected: %v", err)
	}
}

func TestBoundedProbeEscalatesWhenTermIgnored(t *testing.T) {
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := runBoundedProbe(ctx, "/bin/sh", []string{"-c", `trap '' TERM; echo ready > "$1"; exec /bin/sleep 30`, "probe", ready})
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("probe did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("probe ignoring TERM was not killed")
	}
}

func TestBoundedProbeRejectsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := runBoundedProbe(ctx, "/nonexistent/probe", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled probe: %v", err)
	}
}

func TestSSHProbeCancelsOwnedProcessGroup(t *testing.T) {
	testOwnedProbeGroup(t, func(ctx context.Context, command string) error {
		probe := SSHProbe{Name: "ssh", Command: command, Host: "example.org", Count: 1, Interval: time.Second,
			Options: SSHOptions{KeyType: "rsa", Port: 22, AddressFamily: "0"}}
		_, err := probe.Once(ctx)
		return err
	})
}

func TestPingProbesCancelOwnedProcessGroup(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(context.Context, string) error
	}{
		{"tcp-calibration", func(ctx context.Context, command string) error {
			_, err := (TCPPingProbe{Name: "tcp", Command: command}).calibration(ctx)
			return err
		}},
		{"tcp-measurement", func(ctx context.Context, command string) error {
			_, err := (TCPPingProbe{Name: "tcp", Command: command, Host: "example.org", Count: 1}).once(ctx, 1000)
			return err
		}},
		{"nfs-calibration", func(ctx context.Context, command string) error {
			_, err := (NFSpingProbe{Name: "nfs", Command: command}).calibration(ctx)
			return err
		}},
		{"nfs-measurement", func(ctx context.Context, command string) error {
			_, err := (NFSpingProbe{Name: "nfs", Command: command, Host: "example.org", Count: 1}).once(ctx, 1000)
			return err
		}},
		{"echoping", func(ctx context.Context, command string) error {
			_, err := (EchoPingProbe{Name: "echo", Command: command, Host: "example.org", Count: 1, Interval: time.Second, Options: EchoPingOptions{Timeout: "5"}}).Once(ctx)
			return err
		}},
		{"qstat", func(ctx context.Context, command string) error {
			_, err := (QstatProbe{Name: "q", Command: command, Host: "example.org", Count: 1, Interval: time.Second, Options: QstatOptions{Game: "q3s", Timeout: "5"}}).Once(ctx)
			return err
		}},
		{"sipsak", func(ctx context.Context, command string) error {
			_, err := (SipSakProbe{Name: "sip", Command: command, Host: "example.org", Count: 1, Interval: time.Second, Options: SipSakOptions{Timeout: 5 * time.Second}}).Once(ctx)
			return err
		}},
		{"traceroute", func(ctx context.Context, command string) error {
			_, err := (TraceroutePingProbe{Name: "trace", Command: command, Host: "127.0.0.1", DestHost: "127.0.0.1", Count: 1, MinTTL: 1, MaxTTL: 1, Wait: 0.1, Interval: time.Second}).trace(ctx)
			return err
		}},
		{"irtt-version", func(ctx context.Context, command string) error {
			return (IRTTProbe{Command: command}).CheckVersion(ctx)
		}},
		{"irtt-measurement", func(ctx context.Context, command string) error {
			_, err := (IRTTProbe{Name: "irtt", Command: command, Host: "localhost", Count: 1, Interval: time.Second, Options: IRTTOptions{Metric: "rtt", SampleInterval: time.Second}}).Once(ctx)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { testOwnedProbeGroup(t, tc.run) })
	}
}

func testOwnedProbeGroup(t *testing.T, run func(context.Context, string) error) {
	t.Helper()
	dir := t.TempDir()
	child, command := filepath.Join(dir, "child"), filepath.Join(dir, "keyscan")
	markers, ready := filepath.Join(dir, "markers"), filepath.Join(dir, "ready")
	if err := os.WriteFile(child, []byte("#!/bin/sh\ntrap 'echo child >> \"$MARKER\"; exit 0' TERM\necho ready > \"$READY\"\nwhile :; do sleep 0.05; done\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(command, []byte("#!/bin/sh\n\"$CHILD\" &\nchild=$!\ntrap 'wait \"$child\"; echo parent >> \"$MARKER\"; exit 0' TERM\nwait \"$child\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHILD", child)
	t.Setenv("MARKER", markers)
	t.Setenv("READY", ready)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, command)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("probe child did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("probe cancellation: %v", err)
	}
	data, err := os.ReadFile(markers)
	if err != nil || !strings.Contains(string(data), "child\n") || !strings.Contains(string(data), "parent\n") {
		t.Fatalf("probe group did not terminate and reap its child: %q, %v", data, err)
	}
}
