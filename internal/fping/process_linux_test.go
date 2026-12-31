//go:build linux

package fping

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

func TestProcessCancellationTerminatesOwnedGroup(t *testing.T) {
	dir := t.TempDir()
	child, command := filepath.Join(dir, "child"), filepath.Join(dir, "probe")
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
	control := exec.Command("/bin/sleep", "30")
	if err := control.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = control.Process.Kill()
		_ = control.Wait()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := executeProcess(ctx, "fping", command, 0, true, nil)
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
	if err := syscall.Kill(control.Process.Pid, 0); err != nil {
		t.Fatalf("unrelated control process was affected: %v", err)
	}
}
