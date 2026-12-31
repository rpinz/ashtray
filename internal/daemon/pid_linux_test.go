package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestLockAndStalePID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ashtray.pid")
	lock, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(path); err == nil {
		t.Fatal("duplicate lock succeeded")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pidfile was not removed: %v", err)
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(path); err == nil || !strings.Contains(err.Error(), "running process") {
		t.Fatalf("expected live stale PID rejection, got %v", err)
	}
	if err := os.WriteFile(path, []byte("not-a-pid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(path); err == nil {
		t.Fatal("invalid PID should be rejected")
	}
}

func TestPIDOneIsValidButCannotReplaceRunningInit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ashtray.pid")
	if err := os.WriteFile(path, []byte("1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := openFile(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if pid, err := readPID(file); err != nil || pid != 1 {
		t.Fatalf("PID 1 should be valid: %d, %v", pid, err)
	}
	if os.Getpid() != 1 {
		if _, err := Acquire(path); err == nil || !strings.Contains(err.Error(), "running process 1") {
			t.Fatalf("must not replace another running PID 1: %v", err)
		}
	}
	for _, invalid := range []string{"0", "-1", "invalid"} {
		if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readPID(file); err == nil {
			t.Errorf("accepted invalid PID %q", invalid)
		}
	}
}

func TestStopRejectsUnrelatedProcess(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	path := filepath.Join(t.TempDir(), "ashtray.pid")
	file, err := openFile(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(file, "%d\n", cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}
	err = Stop(path, time.Second)
	if err == nil || !strings.Contains(err.Error(), "refusing to signal") {
		t.Fatalf("expected unrelated process rejection, got %v", err)
	}
	if err := cmd.Process.Signal(unix.Signal(0)); err != nil {
		t.Fatalf("unrelated process was signaled: %v", err)
	}
}
