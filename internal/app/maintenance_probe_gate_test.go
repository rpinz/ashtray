package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	probeutil "github.com/rpinz/ashtray/internal/probe"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestMaintenanceSerialGateSkipsOnlyPausedTargetAndResumes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var checks, pausedRuns, otherRuns, pausedEmits, otherEmits int
	ctx = withMaintenanceProbeGate(ctx, func(_ context.Context, name string) error {
		if name == "paused" {
			checks++
			if checks == 1 {
				return probeutil.ErrSkipCycle
			}
		}
		return nil
	})
	runners := []probeRunner{
		{name: "paused", once: func(context.Context) (message.Message, error) {
			pausedRuns++
			return message.Message{}, nil
		}},
		{name: "other", once: func(context.Context) (message.Message, error) {
			otherRuns++
			return message.Message{}, nil
		}},
	}
	err := runSerialSmokeProbes(ctx, SmokeSchedule{Step: 30 * time.Millisecond}, runners,
		func(string) error { return nil },
		func(name string, _ message.Message) error {
			if name == "paused" {
				pausedEmits++
				cancel()
			} else {
				otherEmits++
			}
			return nil
		})
	if !errors.Is(err, context.Canceled) || checks != 2 || pausedRuns != 1 || pausedEmits != 1 || otherRuns != 1 || otherEmits != 1 {
		t.Fatalf("serial gate: checks=%d paused=%d/%d other=%d/%d err=%v",
			checks, pausedRuns, pausedEmits, otherRuns, otherEmits, err)
	}
}

func TestMaintenanceForkGateSkipsTrafficAndResumes(t *testing.T) {
	var pausedCalls, otherCalls atomic.Int32
	targets := []forkTarget{
		{runner: probeRunner{name: "paused", once: func(context.Context) (message.Message, error) {
			pausedCalls.Add(1)
			return message.Message{}, nil
		}}},
		{runner: probeRunner{name: "other", once: func(context.Context) (message.Message, error) {
			otherCalls.Add(1)
			return message.Message{}, nil
		}}},
	}
	paused := true
	ctx := withMaintenanceProbeGate(context.Background(), func(_ context.Context, name string) error {
		if paused && name == "paused" {
			return probeutil.ErrSkipCycle
		}
		return nil
	})
	results, err := runPerlForkBatches(ctx, targets, 2, time.Second)
	if err != nil || len(results) != 1 || results[0].name != "other" || pausedCalls.Load() != 0 || otherCalls.Load() != 1 {
		t.Fatalf("paused fork result=%v calls=%d/%d err=%v", results, pausedCalls.Load(), otherCalls.Load(), err)
	}
	paused = false
	results, err = runPerlForkBatches(ctx, targets, 2, time.Second)
	if err != nil || len(results) != 2 || pausedCalls.Load() != 1 || otherCalls.Load() != 2 {
		t.Fatalf("resumed fork result=%v calls=%d/%d err=%v", results, pausedCalls.Load(), otherCalls.Load(), err)
	}
}

func TestMaintenanceForkGateErrorsBeforeStartingBatch(t *testing.T) {
	failure := errors.New("gate failure")
	var calls atomic.Int32
	targets := []forkTarget{
		{runner: probeRunner{name: "fail", once: func(context.Context) (message.Message, error) {
			calls.Add(1)
			return message.Message{}, nil
		}}},
		{runner: probeRunner{name: "other", once: func(context.Context) (message.Message, error) {
			calls.Add(1)
			return message.Message{}, nil
		}}},
	}
	ctx := withMaintenanceProbeGate(context.Background(), func(_ context.Context, name string) error {
		if name == "fail" {
			return failure
		}
		return nil
	})
	if _, err := runPerlForkBatches(ctx, targets, 2, time.Second); !errors.Is(err, failure) || calls.Load() != 0 {
		t.Fatalf("failed gate started a batch: calls=%d err=%v", calls.Load(), err)
	}
}

func TestMaintenanceProbeGateCancellationTakesPrecedence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ctx = withMaintenanceProbeGate(ctx, func(context.Context, string) error {
		cancel()
		return probeutil.ErrSkipCycle
	})
	if skipped, err := checkMaintenanceProbeGate(ctx, "site"); skipped || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: skipped=%v err=%v", skipped, err)
	}
}

func TestMaintenanceForkGatePlanWindowBoundaries(t *testing.T) {
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	plan, err := smokeping.NewMaintenancePlan(smokeping.MaintenanceConfig{Enabled: true, Windows: []smokeping.MaintenanceWindow{{
		ID: "pause", Start: start, End: end, Targets: []string{"site/a"}, Senders: []string{"edge"},
		Action: smokeping.MaintenancePauseMeasurements,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	now := start.Add(-time.Nanosecond)
	ctx := withMaintenanceProbeGate(context.Background(), func(_ context.Context, name string) error {
		if plan.DecisionAt(name, "edge", now).PauseMeasurements {
			return probeutil.ErrSkipCycle
		}
		return nil
	})
	var calls atomic.Int32
	targets := []forkTarget{{runner: probeRunner{name: "site/a", once: func(context.Context) (message.Message, error) {
		calls.Add(1)
		return message.Message{}, nil
	}}}}
	for _, step := range []struct {
		at   time.Time
		want int
	}{
		{start.Add(-time.Nanosecond), 1},
		{start, 0},
		{end.Add(-time.Nanosecond), 0},
		{end, 1},
	} {
		now = step.at
		results, err := runPerlForkBatches(ctx, targets, 1, time.Second)
		if err != nil || len(results) != step.want {
			t.Fatalf("at %s: results=%v err=%v", now, results, err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("unexpected probe calls across window boundaries: %d", calls.Load())
	}
}
