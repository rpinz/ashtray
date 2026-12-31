package rrd

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
)

const (
	lockRetryLimit = time.Second
	lockRetryDelay = 50 * time.Millisecond
)

func runUpdate(ctx context.Context, command string, args []string) error {
	return retryLocked(ctx, args, func() (bool, error) {
		data, err := exec.CommandContext(ctx, command, args...).CombinedOutput()
		if err == nil {
			return false, nil
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		detail := strings.TrimSpace(string(data))
		return lockContention(err, detail), fmt.Errorf("rrdtool update: %w: %s", err, detail)
	})
}

// retryLocked repeats an idempotent rrdtool operation while another process
// holds the RRD lock, within a short bound. Other failures return immediately.
func retryLocked(ctx context.Context, args []string, attempt func() (locked bool, err error)) error {
	deadline := time.Now().Add(lockRetryLimit)
	warned := false
	for {
		locked, err := attempt()
		if err == nil || !locked || !time.Now().Before(deadline) {
			return err
		}
		if !warned {
			logging.Printf("ashtray.plugins.rrd", "WARNING", "%s; retrying briefly", lockSubject(args))
			warned = true
		}
		wait := time.Until(deadline)
		if wait > lockRetryDelay {
			wait = lockRetryDelay
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func lockContention(err error, detail string) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && detail == "ERROR: could not lock RRD"
}

func lockSubject(args []string) string {
	switch args[0] {
	case "update", "info", "lastupdate", "fetch":
		if len(args) > 1 {
			return fmt.Sprintf("rrdtool %s locked %q", args[0], args[1])
		}
	}
	return "rrdtool " + args[0] + " found an RRD locked"
}
