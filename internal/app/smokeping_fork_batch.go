package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	probeutil "github.com/rpinz/ashtray/internal/probe"
)

type forkTarget struct {
	runner  probeRunner
	pings   int
	timeout time.Duration
}

type forkResult struct {
	name    string
	message message.Message
}

type perlForkTargetConfig struct {
	name    string
	pings   int
	timeout time.Duration
}

type perlForkBatchConfig struct {
	family       string
	forks        int
	probeTimeout time.Duration
	step         time.Duration
	targets      []perlForkTargetConfig
}

type perlForkBatch struct {
	config  perlForkBatchConfig
	targets []forkTarget
	timeout time.Duration
}

func bindPerlForkBatches(configs []perlForkBatchConfig, runners []probeRunner) ([]perlForkBatch, map[string]bool, error) {
	byName := make(map[string]probeRunner, len(runners))
	for _, runner := range runners {
		byName[runner.name] = runner
	}
	claimed := make(map[string]bool)
	batches := make([]perlForkBatch, 0, len(configs))
	for _, config := range configs {
		if config.family == "" || config.step <= 0 || config.forks < 1 || config.forks > 1000 || len(config.targets) == 0 || len(config.targets) > 1000 {
			return nil, nil, errors.New("invalid Perl fork family")
		}
		batch := perlForkBatch{config: config}
		for _, target := range config.targets {
			runner, ok := byName[target.name]
			if !ok || runner.once == nil || claimed[target.name] {
				return nil, nil, fmt.Errorf("invalid Perl fork target %q", target.name)
			}
			claimed[target.name] = true
			batch.targets = append(batch.targets, forkTarget{runner: runner, pings: target.pings, timeout: target.timeout})
		}
		var err error
		batch.timeout, err = perlForkDeadline(batch.targets, config.probeTimeout)
		if err != nil {
			return nil, nil, fmt.Errorf("Perl fork family %q: %w", config.family, err)
		}
		batches = append(batches, batch)
	}
	return batches, claimed, nil
}

func (batch perlForkBatch) runCycle(ctx context.Context, emit func(string, message.Message) error) error {
	results, err := runPerlForkBatches(ctx, batch.targets, batch.config.forks, batch.timeout)
	if err != nil {
		return err
	}
	for _, result := range results {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := emit(result.name, result.message); err != nil {
			return fmt.Errorf("probe %q: %w", result.name, err)
		}
	}
	return nil
}

func runConcurrentPerlForkBatch(ctx context.Context, batch perlForkBatch, schedule *SmokeSchedule, prepare func(string) error, emit func(string, message.Message) error) error {
	if schedule != nil {
		if schedule.Step != batch.config.step || schedule.Offset < 0 || schedule.Offset >= schedule.Step {
			return errors.New("invalid Perl fork family schedule")
		}
		timer := time.NewTimer(smokeScheduleDelay(time.Now(), *schedule))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	for _, target := range batch.targets {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := prepare(target.runner.name); err != nil {
			return fmt.Errorf("probe %q startup: %w", target.runner.name, err)
		}
	}
	if schedule != nil {
		ctx = probeutil.WithSmokeSchedule(ctx, schedule.Step, schedule.Offset)
	}
	return probeutil.RunCycles(ctx, batch.config.step, func(ctx context.Context) error {
		return batch.runCycle(ctx, emit)
	})
}

// perlForkDeadline uses maxima across the whole family, not just one batch.
func perlForkDeadline(targets []forkTarget, probeTimeout time.Duration) (time.Duration, error) {
	if probeTimeout < 0 {
		return 0, errors.New("negative fork probe timeout")
	}
	maxPings, maxTimeout := 0, probeTimeout
	for _, target := range targets {
		if target.pings <= 0 || target.timeout < 0 {
			return 0, errors.New("invalid fork target deadline")
		}
		if target.pings > maxPings {
			maxPings = target.pings
		}
		if target.timeout > maxTimeout {
			maxTimeout = target.timeout
		}
	}
	if maxPings > 0 && maxTimeout > time.Duration(math.MaxInt64-int64(time.Second))/time.Duration(maxPings) {
		return 0, errors.New("fork deadline exceeds duration limit")
	}
	return time.Second + time.Duration(maxPings)*maxTimeout, nil
}

// runPerlForkBatches waits at each batch barrier and omits timed-out results.
// Each target must honor context cancellation before the function can return.
func runPerlForkBatches(ctx context.Context, targets []forkTarget, forks int, timeout time.Duration) ([]forkResult, error) {
	if forks <= 0 || forks > 1000 || timeout <= 0 {
		return nil, errors.New("invalid fork batch settings")
	}
	for _, target := range targets {
		if target.runner.once == nil {
			return nil, fmt.Errorf("probe %q cannot run in a fork batch", target.runner.name)
		}
	}
	type outcome struct {
		result   forkResult
		err      error
		finished time.Time
	}
	var results []forkResult
	for end := len(targets); end > 0; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		start := end - forks
		if start < 0 {
			start = 0
		}
		var active []probeRunner
		for i := end - 1; i >= start; i-- {
			runner := targets[i].runner
			skip, err := checkMaintenanceProbeGate(ctx, runner.name)
			if err != nil {
				return nil, err
			}
			if !skip {
				active = append(active, runner)
			}
		}
		batch, cancel := context.WithTimeout(ctx, timeout)
		deadline, _ := batch.Deadline()
		outcomes := make(chan outcome, len(active))
		for _, runner := range active {
			go func() {
				msg, err := runner.once(batch)
				outcomes <- outcome{forkResult{runner.name, msg}, err, time.Now()}
			}()
		}
		var batchErr error
		for range active {
			outcome := <-outcomes
			if probeutil.HasCleanupError(outcome.err) {
				batchErr = errors.Join(batchErr, outcome.err)
				continue
			}
			if !outcome.finished.Before(deadline) {
				if ctx.Err() == nil {
					logging.Printf("ashtray.smokeping", "WARNING", "probe %q exceeded Perl fork batch timeout", outcome.result.name)
				}
				continue
			}
			if outcome.err != nil {
				batchErr = errors.Join(batchErr, fmt.Errorf("probe %q: %w", outcome.result.name, outcome.err))
			} else {
				results = append(results, outcome.result)
			}
		}
		cancel()
		if batchErr != nil {
			return nil, batchErr
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end = start
	}
	return results, nil
}
