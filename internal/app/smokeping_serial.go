package app

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	probeutil "github.com/rpinz/ashtray/internal/probe"
)

func smokeOffset(step int, offset string) (time.Duration, error) {
	if step <= 0 {
		return 0, errors.New("SmokePing schedule requires a positive step")
	}
	if offset == "random" {
		return time.Duration(rand.Int63n(int64(step))) * time.Second, nil
	}
	percent, err := strconv.ParseUint(strings.TrimSuffix(offset, "%"), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid offset: %w", err)
	}
	interval := time.Duration(step) * time.Second
	n := time.Duration(percent % 100)
	return interval/100*n + interval%100*n/100, nil
}

type probeRunner struct {
	name string
	run  func(context.Context, func(message.Message) error) error
	once func(context.Context) (message.Message, error)
}

func runSerialSmokeProbes(ctx context.Context, schedule SmokeSchedule, runners []probeRunner, prepare func(string) error, emit func(string, message.Message) error) error {
	return runSerialSmokeProbesWithBatches(ctx, schedule, runners, nil, prepare, emit)
}

func runSerialSmokeProbesWithBatches(ctx context.Context, schedule SmokeSchedule, runners []probeRunner, batches []perlForkBatch, prepare func(string) error, emit func(string, message.Message) error) error {
	if schedule.Step <= 0 || schedule.Offset < 0 || schedule.Offset >= schedule.Step {
		return errors.New("invalid serial SmokePing schedule")
	}
	membership := make(map[string]int)
	for i, batch := range batches {
		if batch.config.step != schedule.Step {
			return errors.New("Perl fork family step differs from serial schedule")
		}
		for _, target := range batch.targets {
			membership[target.runner.name] = i
		}
	}
	for _, runner := range runners {
		if runner.once == nil {
			return fmt.Errorf("probe %q does not support serial SmokePing scheduling", runner.name)
		}
	}
	timer := time.NewTimer(smokeScheduleDelay(time.Now(), schedule))
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C:
	}
	for _, runner := range runners {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := prepare(runner.name); err != nil {
			return fmt.Errorf("probe %q startup: %w", runner.name, err)
		}
	}
	ctx = probeutil.WithSmokeSchedule(ctx, schedule.Step, schedule.Offset)
	return probeutil.RunCycles(ctx, schedule.Step, func(ctx context.Context) error {
		finished := make(map[int]bool, len(batches))
		for _, runner := range runners {
			if err := ctx.Err(); err != nil {
				return err
			}
			if index, ok := membership[runner.name]; ok {
				if finished[index] {
					continue
				}
				finished[index] = true
				if err := batches[index].runCycle(ctx, emit); err != nil {
					return fmt.Errorf("Perl fork family %q: %w", batches[index].config.family, err)
				}
				continue
			}
			skip, err := checkMaintenanceProbeGate(ctx, runner.name)
			if err != nil {
				return err
			}
			if skip {
				continue
			}
			msg, err := runner.once(ctx)
			if errors.Is(err, probeutil.ErrSkipCycle) {
				continue
			}
			if err != nil {
				return fmt.Errorf("probe %q: %w", runner.name, err)
			}
			if err := emit(runner.name, msg); err != nil {
				return fmt.Errorf("probe %q: %w", runner.name, err)
			}
		}
		return nil
	})
}
