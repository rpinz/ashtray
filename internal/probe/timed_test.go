package probe

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func TestSmokeNextDelay(t *testing.T) {
	schedule := smokeSchedule{step: 10 * time.Second, offset: 2500 * time.Millisecond}
	for _, tc := range []struct {
		start, end, want time.Duration
	}{
		{12500 * time.Millisecond, 13 * time.Second, 9500 * time.Millisecond},
		{2500 * time.Millisecond, 12600 * time.Millisecond, 0},
		{4600 * time.Millisecond, 12600 * time.Millisecond, 9900 * time.Millisecond},
		{2500 * time.Millisecond, 13 * time.Second, 9500 * time.Millisecond},
	} {
		start, end := time.Unix(0, int64(tc.start)), time.Unix(0, int64(tc.end))
		if got := smokeNextDelay(start, end, schedule); got != tc.want {
			t.Errorf("start %s, end %s: got %s, want %s", tc.start, tc.end, got, tc.want)
		}
	}
}

func TestRunTimedSmokeSchedule(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	step := 500 * time.Millisecond
	offset := time.Duration((time.Now().UnixNano() + int64(200*time.Millisecond)) % int64(step))
	ctx = WithSmokeSchedule(ctx, step, offset)
	var starts []time.Time
	err := RunTimed(ctx, time.Hour, func(context.Context) (message.Message, error) {
		starts = append(starts, time.Now())
		return message.Message{}, nil
	}, func(message.Message) error {
		if len(starts) == 2 {
			cancel()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || len(starts) != 2 || starts[1].Sub(starts[0]) > time.Second {
		t.Fatalf("aligned runs: %v, %v", starts, err)
	}
}

func TestRunTimedRejectsInvalidSmokeScheduleBeforeProbe(t *testing.T) {
	ctx := WithSmokeSchedule(context.Background(), time.Second, time.Second)
	called := false
	err := RunTimed(ctx, time.Second, func(context.Context) (message.Message, error) {
		called = true
		return message.Message{}, nil
	}, func(message.Message) error { return nil })
	if err == nil || called {
		t.Fatalf("invalid schedule: called=%v err=%v", called, err)
	}
}

func TestRunTimedCycleGatePauseResume(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var gateCalls, probes, emissions int
	var gateTimes []time.Time
	ctx = WithCycleGate(ctx, func(context.Context) error {
		gateCalls++
		gateTimes = append(gateTimes, time.Now())
		if gateCalls == 1 {
			return ErrSkipCycle
		}
		return nil
	})
	err := RunTimed(ctx, 25*time.Millisecond, func(context.Context) (message.Message, error) {
		probes++
		return message.Message{}, nil
	}, func(message.Message) error {
		emissions++
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || gateCalls != 2 || probes != 1 || emissions != 1 {
		t.Fatalf("gate pause/resume: gate=%d probes=%d emissions=%d err=%v", gateCalls, probes, emissions, err)
	}
	if gateTimes[1].Sub(gateTimes[0]) < 20*time.Millisecond {
		t.Fatalf("skip bypassed cycle scheduling: gate times %v", gateTimes)
	}
}

func TestRunTimedCycleGateIsOptIn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var probes, emissions int
	err := RunTimed(ctx, time.Hour, func(context.Context) (message.Message, error) {
		probes++
		return message.Message{}, nil
	}, func(message.Message) error {
		emissions++
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || probes != 1 || emissions != 1 {
		t.Fatalf("default runner behavior changed: probes=%d emissions=%d err=%v", probes, emissions, err)
	}
}

func TestRunTimedCycleGatePreservesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var probes, emissions int
	ctx = WithCycleGate(ctx, func(context.Context) error {
		cancel()
		return ErrSkipCycle
	})
	err := RunTimed(ctx, time.Millisecond, func(context.Context) (message.Message, error) {
		probes++
		return message.Message{}, nil
	}, func(message.Message) error {
		emissions++
		return nil
	})
	if !errors.Is(err, context.Canceled) || probes != 0 || emissions != 0 {
		t.Fatalf("cancellation during gate: probes=%d emissions=%d err=%v", probes, emissions, err)
	}
}
