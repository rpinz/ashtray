//go:build linux

package probe

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"
)

func TestCommandBoundsDrainAfterLeaderExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := NewCommand(ctx, "/bin/sh", "-c", "(sleep 1.5) & exit 0")
	var output bytes.Buffer
	cmd.Stdout = &output
	start := time.Now()
	err := RunCommand(ctx, cmd)
	if !errors.Is(err, exec.ErrWaitDelay) || time.Since(start) > 3*time.Second {
		t.Fatalf("unbounded output drain: %v after %s", err, time.Since(start))
	}
	// Allow the fixture's short-lived descendant to exit before the test ends.
	time.Sleep(time.Second)
}

func TestCommandReportsUnobservableLeader(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		cmd := NewCommand(ctx, "/bin/true")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if _, err := cmd.Process.Wait(); err != nil {
			t.Fatal(err)
		}
		if canceled {
			cancel()
		}
		err := WaitCommand(ctx, cmd)
		cancel()
		if !HasCleanupError(err) {
			t.Fatalf("unobservable process was not reported: %v", err)
		}
	}
}
