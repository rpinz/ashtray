//go:build linux

package probe

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"golang.org/x/sys/unix"
)

// NewCommand isolates the command in a process group owned by its leader.
func NewCommand(_ context.Context, command string, args ...string) *exec.Cmd {
	cmd := exec.Command(command, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	return cmd
}

// WaitCommand waits for a started NewCommand, terminating its group on cancellation.
func WaitCommand(ctx context.Context, cmd *exec.Cmd) error {
	observe := func(flags int) error {
		var info unix.Siginfo
		for {
			err := unix.Waitid(unix.P_PID, cmd.Process.Pid, &info, flags, nil)
			if !errors.Is(err, unix.EINTR) {
				return err
			}
		}
	}
	observationError := func(err error) error {
		// A failed observation does not establish that the PID is still
		// owned by this command, so signaling it could affect another process.
		_ = cmd.Wait()
		logging.Printf("ashtray.probe", "ERROR", "cannot observe probe process: %v", err)
		return errors.Join(ctx.Err(), &CommandCleanupError{Err: fmt.Errorf("observe probe process: %w", err)})
	}
	waitable := make(chan error, 1)
	go func() {
		waitable <- observe(unix.WEXITED | unix.WNOWAIT)
	}()
	var waitErr error
	waited := false
	select {
	case err := <-waitable:
		waited, waitErr = true, err
		if err != nil {
			return observationError(err)
		}
		if ctx.Err() == nil {
			return cmd.Wait()
		}
	case <-ctx.Done():
		if err := observe(unix.WEXITED | unix.WNOWAIT | unix.WNOHANG); err != nil {
			return observationError(err)
		}
	}
	// The leader remains unreaped until after both signals, preventing
	// reuse of its PID as an unrelated process-group ID.
	termErr := unix.Kill(-cmd.Process.Pid, unix.SIGTERM)
	timer := time.NewTimer(100 * time.Millisecond)
	<-timer.C
	killErr := unix.Kill(-cmd.Process.Pid, unix.SIGKILL)
	if !waited {
		waitErr = <-waitable
	}
	_ = cmd.Wait()
	if errors.Is(termErr, unix.ESRCH) {
		termErr = nil
	}
	if errors.Is(killErr, unix.ESRCH) {
		killErr = nil
	}
	if termErr != nil || killErr != nil || waitErr != nil {
		logging.Printf("ashtray.probe", "ERROR", "cannot terminate probe process group: %v", errors.Join(termErr, killErr, waitErr))
		return errors.Join(ctx.Err(), &CommandCleanupError{Err: fmt.Errorf("terminate probe process group: %w", errors.Join(termErr, killErr, waitErr))})
	}
	return ctx.Err()
}
