package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSenderFreshnessChecksSurfaceErrorsAndStop(t *testing.T) {
	sentinel := errors.New("persistence failed")
	calls := 0
	err := runSenderFreshnessChecks(context.Background(), []senderFreshnessCheck{
		{sender: "edge", target: "site/router", check: func(now time.Time) error {
			calls++
			if now.IsZero() {
				t.Error("zero check time")
			}
			return sentinel
		}},
		{sender: "other", target: "site/router", check: func(time.Time) error {
			t.Error("continued after failed check")
			return nil
		}},
	}, time.Second, nil)
	if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), `"edge"`) ||
		!strings.Contains(err.Error(), `"site/router"`) || calls != 1 {
		t.Fatalf("check failure: %v, calls=%d", err, calls)
	}
}

func TestSenderFreshnessChecksHonorCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	err := runSenderFreshnessChecks(ctx, []senderFreshnessCheck{
		{check: func(time.Time) error { calls++; cancel(); return nil }},
		{check: func(time.Time) error { t.Error("checked after cancellation"); return nil }},
	}, time.Second, nil)
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("cancellation: %v, calls=%d", err, calls)
	}
}

func TestSenderFreshnessChecksWakeOnObservation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wake := make(chan struct{}, 1)
	called := make(chan struct{}, 2)
	done := make(chan error, 1)
	go func() {
		done <- runSenderFreshnessChecks(ctx, []senderFreshnessCheck{
			{check: func(time.Time) error { called <- struct{}{}; return nil }},
		}, time.Hour, wake)
	}()
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("initial freshness check not run")
	}
	wake <- struct{}{}
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("accepted sample did not wake the checker")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("checker shutdown: %v", err)
	}
}
