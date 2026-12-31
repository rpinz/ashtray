package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	probeutil "github.com/rpinz/ashtray/internal/probe"
)

func TestPerlForkDeadlineUsesFamilyMaxima(t *testing.T) {
	targets := []forkTarget{{pings: 2, timeout: time.Second}, {pings: 1, timeout: 2 * time.Second}}
	if got, err := perlForkDeadline(targets, time.Second); err != nil || got != 5*time.Second {
		t.Fatalf("family deadline = %s, %v", got, err)
	}
	if _, err := perlForkDeadline([]forkTarget{{pings: 2, timeout: time.Duration(math.MaxInt64)}}, 0); err == nil {
		t.Fatal("overflowing family deadline accepted")
	}
	if _, err := perlForkDeadline([]forkTarget{{pings: 0}}, 0); err == nil {
		t.Fatal("invalid ping count accepted")
	}
}

func TestPerlForkBatchScheduling(t *testing.T) {
	for _, serial := range []bool{false, true} {
		t.Run(fmt.Sprint("serial=", serial), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var mu sync.Mutex
			var events []string
			record := func(event string) {
				mu.Lock()
				defer mu.Unlock()
				events = append(events, event)
			}
			startedB := make(chan struct{})
			run := func(name string) func(context.Context) (message.Message, error) {
				return func(ctx context.Context) (message.Message, error) {
					record("start:" + name)
					if name == "b" {
						close(startedB)
					}
					if name == "a" {
						select {
						case <-startedB:
						case <-ctx.Done():
							return message.Message{}, ctx.Err()
						}
					}
					return message.Message{Source: name}, nil
				}
			}
			runners := []probeRunner{{name: "a", once: run("a")}, {name: "b", once: run("b")}, {name: "other", once: run("other")}}
			config := perlForkBatchConfig{family: "DNS", forks: 2, step: 10 * time.Millisecond, targets: []perlForkTargetConfig{{name: "a", pings: 1}, {name: "b", pings: 1}}}
			batches, _, err := bindPerlForkBatches([]perlForkBatchConfig{config}, runners)
			if err != nil {
				t.Fatal(err)
			}
			emitted := 0
			emit := func(name string, msg message.Message) error {
				if name != msg.Source {
					t.Errorf("wrong source: %s %s", name, msg.Source)
				}
				record("emit:" + name)
				emitted++
				if (!serial && emitted == 2) || (serial && emitted == 3) {
					cancel()
				}
				return nil
			}
			prepare := func(name string) error { record("prepare:" + name); return nil }
			if serial {
				err = runSerialSmokeProbesWithBatches(ctx, SmokeSchedule{Step: config.step}, runners, batches, prepare, emit)
			} else {
				err = runConcurrentPerlForkBatch(ctx, batches[0], nil, prepare, emit)
			}
			expected := 2
			if serial {
				expected++
			}
			if !errors.Is(err, context.Canceled) || emitted != expected {
				t.Fatalf("batch scheduling: events=%v err=%v", events, err)
			}
			if serial {
				var other, batchEmit int
				for i, event := range events {
					if event == "start:other" {
						other = i
					}
					if event == "emit:a" || event == "emit:b" {
						batchEmit = i
					}
				}
				if other <= batchEmit {
					t.Fatalf("serial family barrier not respected: %v", events)
				}
			}
		})
	}
}

func TestBindPerlForkBatches(t *testing.T) {
	run := func(context.Context) (message.Message, error) { return message.Message{}, nil }
	runners := []probeRunner{{name: "a", once: run}, {name: "b", once: run}}
	config := perlForkBatchConfig{
		family: "DNS", forks: 2, step: time.Second, probeTimeout: time.Second,
		targets: []perlForkTargetConfig{{name: "a", pings: 2}, {name: "b", pings: 1, timeout: 2 * time.Second}},
	}
	batches, claimed, err := bindPerlForkBatches([]perlForkBatchConfig{config}, runners)
	if err != nil || len(batches) != 1 || batches[0].timeout != 5*time.Second || !claimed["a"] || !claimed["b"] {
		t.Fatalf("bound fork family: %+v %v %v", batches, claimed, err)
	}
	for _, invalid := range []perlForkBatchConfig{
		{family: "DNS", forks: 0, step: time.Second, targets: config.targets},
		{family: "DNS", forks: 1, step: time.Second, targets: []perlForkTargetConfig{{name: "missing", pings: 1}}},
		{family: "DNS", forks: 1, step: time.Second, targets: []perlForkTargetConfig{{name: "a", pings: 1}, {name: "a", pings: 1}}},
	} {
		if _, _, err := bindPerlForkBatches([]perlForkBatchConfig{invalid}, runners); err == nil {
			t.Fatalf("accepted invalid family: %+v", invalid)
		}
	}
}

func TestPerlForkBatchesBarrier(t *testing.T) {
	started := make(chan string, 4)
	release := make(chan struct{})
	finished := make(chan struct{})
	targets := make([]forkTarget, 0, 4)
	for _, name := range []string{"a", "b", "c", "d"} {
		name := name
		targets = append(targets, forkTarget{runner: probeRunner{name: name, once: func(ctx context.Context) (message.Message, error) {
			started <- name
			if name == "c" {
				select {
				case <-release:
				case <-ctx.Done():
					return message.Message{}, ctx.Err()
				}
			}
			if name == "d" {
				close(finished)
			}
			return message.Message{Source: name}, nil
		}}})
	}
	done := make(chan error, 1)
	go func() {
		results, err := runPerlForkBatches(context.Background(), targets, 2, 5*time.Second)
		if err == nil && len(results) != 4 {
			err = errors.New("missing batch results")
		}
		done <- err
	}()
	first, second := <-started, <-started
	if !((first == "c" && second == "d") || (first == "d" && second == "c")) {
		t.Fatalf("wrong first batch: %q, %q", first, second)
	}
	<-finished
	select {
	case name := <-started:
		t.Fatalf("next batch started before barrier: %s", name)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	third, fourth := <-started, <-started
	if !((third == "a" && fourth == "b") || (third == "b" && fourth == "a")) {
		t.Fatalf("wrong second batch: %q, %q", third, fourth)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestPerlForkBatchesTimeoutAndCancellation(t *testing.T) {
	wait := func(ctx context.Context) (message.Message, error) {
		<-ctx.Done()
		return message.Message{}, ctx.Err()
	}
	targets := []forkTarget{
		{runner: probeRunner{name: "fast", once: func(context.Context) (message.Message, error) {
			return message.Message{Source: "fast"}, nil
		}}},
		{runner: probeRunner{name: "slow", once: wait}},
	}
	results, err := runPerlForkBatches(context.Background(), targets, 2, 100*time.Millisecond)
	if err != nil || len(results) != 1 || results[0].name != "fast" {
		t.Fatalf("timed-out result not omitted: %#v, %v", results, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := runPerlForkBatches(ctx, targets, 2, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("parent cancellation: %v", err)
	}
	started := make(chan struct{})
	targets[1].runner.once = func(ctx context.Context) (message.Message, error) {
		close(started)
		return wait(ctx)
	}
	ctx, cancel = context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := runPerlForkBatches(ctx, targets, 2, time.Second)
		done <- err
	}()
	<-started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("active parent cancellation: %v", err)
	}
	failure := errors.New("termination failed")
	targets[1].runner.once = func(ctx context.Context) (message.Message, error) {
		<-ctx.Done()
		return message.Message{}, errors.Join(ctx.Err(), &probeutil.CommandCleanupError{Err: failure})
	}
	if _, err := runPerlForkBatches(context.Background(), targets, 2, 100*time.Millisecond); !errors.Is(err, failure) {
		t.Fatalf("cleanup failure hidden by batch timeout: %v", err)
	}
}

func TestPerlForkBatchesWaitForTimedOutCleanup(t *testing.T) {
	cleanupStarted := make(chan struct{})
	releaseCleanup := make(chan struct{})
	nextStarted := make(chan struct{})
	targets := []forkTarget{
		{runner: probeRunner{name: "next", once: func(context.Context) (message.Message, error) {
			close(nextStarted)
			return message.Message{Source: "next"}, nil
		}}},
		{runner: probeRunner{name: "slow", once: func(ctx context.Context) (message.Message, error) {
			<-ctx.Done()
			close(cleanupStarted)
			<-releaseCleanup
			return message.Message{}, ctx.Err()
		}}},
	}
	done := make(chan []forkResult, 1)
	errs := make(chan error, 1)
	go func() {
		results, err := runPerlForkBatches(context.Background(), targets, 1, 100*time.Millisecond)
		done <- results
		errs <- err
	}()
	<-cleanupStarted
	select {
	case <-nextStarted:
		t.Fatal("next batch started before timed-out target finished cleanup")
	default:
	}
	close(releaseCleanup)
	results, err := <-done, <-errs
	if err != nil || len(results) != 1 || results[0].name != "next" {
		t.Fatalf("next batch did not receive a fresh deadline: %#v, %v", results, err)
	}
}
