//go:build !linux

package probe

import (
	"context"
	"os/exec"
	"time"
)

// NewCommand creates a command with direct-child cancellation.
func NewCommand(ctx context.Context, command string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.WaitDelay = time.Second
	return cmd
}

// WaitCommand waits for a started NewCommand.
func WaitCommand(_ context.Context, cmd *exec.Cmd) error {
	return cmd.Wait()
}
