package probe

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func TestRunTimedSkipCycleAndCancellation(t *testing.T) {
	for _, aligned := range []bool{false, true} {
		t.Run(fmt.Sprint(aligned), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if aligned {
				ctx = WithSmokeSchedule(ctx, 100*time.Millisecond, 0)
			}

			var calls, emissions int
			err := RunTimed(ctx, 100*time.Millisecond, func(context.Context) (message.Message, error) {
				calls++
				if calls == 1 {
					return message.Message{}, fmt.Errorf("temporary: %w", ErrSkipCycle)
				}
				return message.Message{Source: "success"}, nil
			}, func(msg message.Message) error {
				emissions++
				if msg.Source != "success" {
					t.Errorf("unexpected emission: %#v", msg)
				}
				cancel()
				return nil
			})
			if !errors.Is(err, context.Canceled) || calls != 2 || emissions != 1 {
				t.Fatalf("calls=%d emissions=%d err=%v", calls, emissions, err)
			}
		})
	}
}

func TestRunTimedCancellationWhileSkipping(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	err := RunTimed(ctx, time.Hour, func(context.Context) (message.Message, error) {
		calls++
		cancel()
		return message.Message{}, ErrSkipCycle
	}, func(message.Message) error {
		t.Error("skipped cycle emitted")
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
