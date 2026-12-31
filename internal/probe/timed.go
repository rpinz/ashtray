// Package probe contains shared probe execution helpers.
package probe

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

type smokeScheduleKey struct{}
type cycleGateKey struct{}
type intervalSourceKey struct{}

type smokeSchedule struct {
	step, offset time.Duration
}

// CycleGate runs before each measurement cycle. Returning ErrSkipCycle skips
// the measurement and its emission while preserving the runner's schedule.
type CycleGate func(context.Context) error

// ErrSkipCycle asks RunTimed to skip emission and wait for the next cycle.
var ErrSkipCycle = errors.New("skip probe cycle")

// WithCycleGate explicitly installs an optional pre-cycle gate in ctx. Without
// an installed gate, timed-runner behavior is unchanged. The gate must return
// ErrSkipCycle to pause one cycle; any other error stops the runner.
func WithCycleGate(ctx context.Context, gate CycleGate) context.Context {
	if gate == nil {
		return ctx
	}
	return context.WithValue(ctx, cycleGateKey{}, gate)
}

// WithIntervalSource supplies the interval used after each completed cycle.
// The source must always return a positive duration.
func WithIntervalSource(ctx context.Context, source func() time.Duration) context.Context {
	if source == nil {
		return ctx
	}
	return context.WithValue(ctx, intervalSourceKey{}, source)
}

// WithSmokeSchedule aligns subsequent timed probe runs to a SmokePing phase.
// The caller must validate 0 <= offset < step and align the initial run.
func WithSmokeSchedule(ctx context.Context, step, offset time.Duration) context.Context {
	return context.WithValue(ctx, smokeScheduleKey{}, smokeSchedule{step: step, offset: offset})
}

// SmokeScheduleDelay returns the time until the next scheduled phase.
func SmokeScheduleDelay(now time.Time, step, offset time.Duration) time.Duration {
	phase := (time.Duration(now.UnixNano()) - offset) % step
	if phase < 0 {
		phase += step
	}
	return step - phase
}

func smokeNextDelay(start, end time.Time, schedule smokeSchedule) time.Duration {
	wait := SmokeScheduleDelay(end, schedule.step, schedule.offset)
	longThreshold := schedule.step/5*4 + schedule.step%5*4/5
	if end.Sub(start) > longThreshold && schedule.step-wait < 300*time.Millisecond {
		return 0
	}
	return wait
}

// RunTimed probes immediately and repeats at the requested interval.
func RunTimed(ctx context.Context, interval time.Duration, once func(context.Context) (message.Message, error), emit func(message.Message) error) error {
	if interval <= 0 || once == nil || emit == nil {
		return errors.New("timed probe requires a positive interval, probe and output")
	}
	return RunCycles(ctx, interval, func(ctx context.Context) error {
		msg, err := once(ctx)
		if err != nil {
			return err
		}
		if err := emit(msg); err != nil {
			return fmt.Errorf("emit result: %w", err)
		}
		return nil
	})
}

// RunCycles repeats one measurement cycle, preserving SmokePing phase and late-cycle behavior.
func RunCycles(ctx context.Context, interval time.Duration, cycle func(context.Context) error) error {
	if interval <= 0 || cycle == nil {
		return errors.New("probe cycle requires a positive interval and function")
	}
	schedule, aligned := ctx.Value(smokeScheduleKey{}).(smokeSchedule)
	if aligned && (schedule.step <= 0 || schedule.offset < 0 || schedule.offset >= schedule.step) {
		return errors.New("invalid SmokePing schedule")
	}
	for {
		start := time.Now()
		var err error
		if gate, installed := ctx.Value(cycleGateKey{}).(CycleGate); installed && gate != nil {
			if err = ctx.Err(); err != nil {
				return err
			}
			err = gate(ctx)
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if err != nil && !errors.Is(err, ErrSkipCycle) {
				return err
			}
			if err == nil {
				err = cycle(ctx)
			}
		} else {
			err = cycle(ctx)
		}
		if err != nil {
			if !errors.Is(err, ErrSkipCycle) {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		currentInterval := interval
		if source, ok := ctx.Value(intervalSourceKey{}).(func() time.Duration); ok {
			currentInterval = source()
			if currentInterval <= 0 {
				return errors.New("probe interval source returned a non-positive duration")
			}
		}
		wait := currentInterval - time.Since(start)
		if aligned {
			wait = smokeNextDelay(start, time.Now(), schedule)
		} else if wait < 0 {
			wait = 0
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
