package probe

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestHasCleanupError(t *testing.T) {
	failure := errors.New("signal failed")
	err := errors.Join(context.Canceled, &CommandCleanupError{Err: failure})
	if !HasCleanupError(fmt.Errorf("command: %w", err)) || !errors.Is(err, failure) || !errors.Is(err, context.Canceled) {
		t.Fatalf("cleanup error lost: %v", err)
	}
	if HasCleanupError(context.Canceled) || HasCleanupError(nil) {
		t.Fatal("ordinary cancellation marked as a cleanup failure")
	}
}
