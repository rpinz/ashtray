//go:build linux

package incidenttrace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCloseCancelsOwnedProcessGroup(t *testing.T) {
	pidfile := filepath.Join(t.TempDir(), "child")
	exe := fixture(t, `sleep 30 & echo "$!" > "`+pidfile+`"; wait`)
	m, err := New(config(exe))
	if err != nil {
		t.Fatal(err)
	}
	ch, err := m.Capture(context.Background(), "a", Incident)
	if err != nil {
		t.Fatal(err)
	}
	var data []byte
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		data, err = os.ReadFile(pidfile)
		if err == nil {
			break
		}
		time.Sleep(time.Millisecond * 5)
	}
	if err != nil {
		m.Close()
		t.Fatalf("child did not start: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		m.Close()
		t.Fatal(err)
	}
	m.Close()
	if r := <-ch; r.Error != "capture timed out or cancelled" {
		t.Fatalf("close result: %+v", r)
	}
	// A killed orphan can briefly remain as a zombie until its new parent reaps it.
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		err = syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		status, readErr := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
		if readErr == nil && strings.Contains(string(status), ") Z ") {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("owned child %d still running", pid)
}
