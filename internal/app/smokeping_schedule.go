package app

import (
	"context"
	"fmt"
	"time"

	"github.com/rpinz/ashtray/internal/probe"
)

func smokeScheduleDelay(now time.Time, schedule SmokeSchedule) time.Duration {
	return probe.SmokeScheduleDelay(now, schedule.Step, schedule.Offset)
}

func smokeRestartDelay(now time.Time, last int64) (time.Duration, error) {
	if last > now.Unix() {
		return 0, fmt.Errorf("last SmokePing timestamp %d is in the future", last)
	}
	if last == now.Unix() {
		return time.Second - time.Duration(now.Nanosecond()), nil
	}
	return 0, nil
}

func waitAfterSmokeTimestamp(ctx context.Context, last int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	delay, err := smokeRestartDelay(time.Now(), last)
	if err != nil || delay == 0 {
		return err
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
