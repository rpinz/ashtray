package app

import (
	"context"
	"fmt"
	"time"
)

type senderFreshnessCheck struct {
	sender string
	target string
	check  func(time.Time) error
}

func runSenderFreshnessChecks(ctx context.Context, checks []senderFreshnessCheck, interval time.Duration, wake <-chan struct{}) error {
	if interval <= 0 {
		return fmt.Errorf("sender freshness check interval must be positive")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		now := time.Now()
		for _, check := range checks {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := check.check(now); err != nil {
				return fmt.Errorf("sender %q target %q freshness alert: %w", check.sender, check.target, err)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		case <-wake:
		}
	}
}
