package probe

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
)

// CommandCleanupError reports that process observation or termination failed.
type CommandCleanupError struct {
	Err error
}

func (e *CommandCleanupError) Error() string { return fmt.Sprintf("probe process cleanup: %v", e.Err) }
func (e *CommandCleanupError) Unwrap() error { return e.Err }

// HasCleanupError distinguishes cleanup failures from ordinary command failures.
func HasCleanupError(err error) bool {
	var cleanup *CommandCleanupError
	return errors.As(err, &cleanup)
}

// RunCommand starts a command and waits for it, respecting cancellation.
// The command must have been constructed with NewCommand using the same context.
func RunCommand(ctx context.Context, cmd *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	return WaitCommand(ctx, cmd)
}
