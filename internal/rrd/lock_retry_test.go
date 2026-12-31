package rrd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpdateLockRetry(t *testing.T) {
	for _, kind := range []string{"smoke", "ashtray"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			command, calls, release := filepath.Join(dir, "rrdtool"), filepath.Join(dir, "calls"), filepath.Join(dir, "release")
			t.Setenv("RRD_TEST_CALLS", calls)
			t.Setenv("RRD_TEST_RELEASE", release)
			script := `#!/bin/sh
echo "$1" >> "$RRD_TEST_CALLS"
if [ "$2" = unrelated ]; then
  echo 'ERROR: invalid data' >&2
  exit 1
fi
if [ "$2" = ambiguous ]; then
  echo 'ERROR: could not lock RRD after writing' >&2
  exit 1
fi
if [ ! -f "$RRD_TEST_RELEASE" ]; then
  echo 'ERROR: could not lock RRD' >&2
  exit 1
fi
`
			if err := os.WriteFile(command, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			run := func(ctx context.Context, args ...string) error {
				if kind == "smoke" {
					return (&SmokeOutput{ctx: ctx, config: SmokeConfig{Command: command}}).run(args)
				}
				return (&Output{ctx: ctx, config: Config{Command: command}}).run(args)
			}
			count := func() int {
				data, _ := os.ReadFile(calls)
				return strings.Count(string(data), "\n")
			}
			if err := run(context.Background(), "update", "unrelated", "1:2"); err == nil || !strings.Contains(err.Error(), "invalid data") || count() != 1 {
				t.Fatalf("unrelated error was retried or lost: %v, calls=%d", err, count())
			}
			if err := os.WriteFile(calls, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := run(context.Background(), "update", "ambiguous", "1:2"); err == nil || count() != 1 {
				t.Fatalf("ambiguous error was retried: %v, calls=%d", err, count())
			}
			if err := os.WriteFile(calls, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := run(context.Background(), "create", "target"); err == nil || count() != 1 {
				t.Fatalf("create error was retried: %v, calls=%d", err, count())
			}
			if err := os.WriteFile(calls, nil, 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 180*time.Millisecond)
			defer cancel()
			if err := run(ctx, "update", "target", "1:2"); !errors.Is(err, context.DeadlineExceeded) || count() < 2 {
				t.Fatalf("cancellation: %v, calls=%d", err, count())
			}
			if err := os.WriteFile(calls, nil, 0600); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			err := run(context.Background(), "update", "target", "1:2")
			if err == nil || !strings.Contains(err.Error(), "could not lock RRD") || count() < 2 || time.Since(start) > 3*time.Second {
				t.Fatalf("persistent lock: %v, calls=%d, duration=%s", err, count(), time.Since(start))
			}
			if err := os.WriteFile(calls, nil, 0600); err != nil {
				t.Fatal(err)
			}
			released := make(chan error, 1)
			go func() {
				time.Sleep(120 * time.Millisecond)
				released <- os.WriteFile(release, nil, 0600)
			}()
			err = run(context.Background(), "update", "target", "1:2")
			if releaseErr := <-released; releaseErr != nil {
				t.Fatal(releaseErr)
			}
			if err != nil || count() < 2 {
				t.Fatalf("transient lock was not retried: %v, calls=%d", err, count())
			}
		})
	}
}

func TestReadLockRetry(t *testing.T) {
	reads := map[string]func(context.Context, string, string) (string, error){
		"info": func(ctx context.Context, command, target string) (string, error) {
			return (&SmokeOutput{config: SmokeConfig{Command: command}}).info(ctx, target)
		},
		"lastupdate": func(ctx context.Context, command, target string) (string, error) {
			return readRRDOutput(ctx, command, 4<<20, "lastupdate", target)
		},
		"fetch": func(ctx context.Context, command, target string) (string, error) {
			return fetchRRDData(ctx, command, target, 1, 2)
		},
	}
	for name, read := range reads {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			command, calls, release := filepath.Join(dir, "rrdtool"), filepath.Join(dir, "calls"), filepath.Join(dir, "release")
			t.Setenv("RRD_TEST_CALLS", calls)
			t.Setenv("RRD_TEST_RELEASE", release)
			script := `#!/bin/sh
echo "$1" >> "$RRD_TEST_CALLS"
if [ "$2" = unrelated ]; then
  echo 'ERROR: invalid data' >&2
  exit 1
fi
if [ "$2" = ambiguous ]; then
  echo 'ERROR: could not lock RRD after writing' >&2
  exit 1
fi
if [ ! -f "$RRD_TEST_RELEASE" ]; then
  echo 'ERROR: could not lock RRD' >&2
  exit 1
fi
echo "read $1"
`
			if err := os.WriteFile(command, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			count := func() int {
				data, _ := os.ReadFile(calls)
				return strings.Count(string(data), "\n")
			}
			reset := func() {
				t.Helper()
				if err := os.WriteFile(calls, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := read(context.Background(), command, "unrelated"); err == nil || !strings.Contains(err.Error(), "invalid data") || count() != 1 {
				t.Fatalf("unrelated error was retried or lost: %v, calls=%d", err, count())
			}
			reset()
			if _, err := read(context.Background(), command, "ambiguous"); err == nil || count() != 1 {
				t.Fatalf("ambiguous error was retried: %v, calls=%d", err, count())
			}
			reset()
			ctx, cancel := context.WithTimeout(context.Background(), 180*time.Millisecond)
			defer cancel()
			if _, err := read(ctx, command, "target"); !errors.Is(err, context.DeadlineExceeded) || count() < 2 {
				t.Fatalf("cancellation: %v, calls=%d", err, count())
			}
			reset()
			released := make(chan error, 1)
			go func() {
				time.Sleep(120 * time.Millisecond)
				released <- os.WriteFile(release, nil, 0600)
			}()
			output, err := read(context.Background(), command, "target")
			if releaseErr := <-released; releaseErr != nil {
				t.Fatal(releaseErr)
			}
			if err != nil || strings.TrimSpace(output) != "read "+name || count() < 2 {
				t.Fatalf("transient lock was not retried: %q, %v, calls=%d", output, err, count())
			}
		})
	}
}
