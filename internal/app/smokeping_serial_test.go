package app

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/message"
	probeutil "github.com/rpinz/ashtray/internal/probe"
)

func TestSerialSmokeConfigUsesSharedDatabaseStep(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	input := `*** General ***
datadir = data
concurrentprobes = no
offset = 25%
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /usr/bin/fping
step = 20
offset = 50%
*** Targets ***
probe = FPing
+ first
host = localhost
+ second
host = 127.0.0.1
`
	input = strings.Replace(input, "datadir = data", "datadir = "+filepath.Join(dir, "data"), 1)
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SmokeSerialSchedule == nil || *cfg.SmokeSerialSchedule != (SmokeSchedule{Step: 10 * time.Second, Offset: 2500 * time.Millisecond}) {
		t.Fatalf("shared schedule: %#v", cfg.SmokeSerialSchedule)
	}
	if len(cfg.SmokeSchedules) != 0 || !strings.Contains(strings.Join(cfg.Warnings, "\n"), "probe-specific step/offset") {
		t.Fatalf("per-target schedules or missing warning: %#v, %q", cfg.SmokeSchedules, cfg.Warnings)
	}
	for _, output := range cfg.SmokeRRD {
		if output.Step != 10 {
			t.Fatalf("RRD step ignores shared schedule: %+v", output)
		}
	}
	for _, settings := range cfg.SmokeSenderConfigs {
		if settings.Step != 10 || settings.Offset != "25%" {
			t.Fatalf("sender settings ignore shared schedule: %+v", settings)
		}
	}
	input = strings.Replace(input, "offset = 25%\n", "", 1)
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if schedule := cfg.SmokeSerialSchedule; schedule == nil || schedule.Offset < 0 || schedule.Offset >= schedule.Step {
		t.Fatalf("default random shared phase: %+v", schedule)
	}
	for _, settings := range cfg.SmokeSenderConfigs {
		if settings.Offset != "random" {
			t.Fatalf("missing random sender phase: %+v", settings)
		}
	}
	input = strings.Replace(input, "concurrentprobes = no\n", "", 1)
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadSmokePingConfig(dir, path)
	if err != nil || cfg.SmokeSerialSchedule != nil {
		t.Fatalf("default concurrency changed: schedule=%+v err=%v", cfg.SmokeSerialSchedule, err)
	}
}

func TestSerialSmokeCyclesPreserveOrderAndSourceRouting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var events []string
	runners := []probeRunner{
		{name: "first", once: func(context.Context) (message.Message, error) {
			events = append(events, "measure:first")
			return message.Message{Source: "first"}, nil
		}},
		{name: "second", once: func(context.Context) (message.Message, error) {
			events = append(events, "measure:second")
			return message.Message{Source: "second"}, nil
		}},
	}
	emitted := 0
	err := runSerialSmokeProbes(ctx, SmokeSchedule{Step: 25 * time.Millisecond}, runners, func(name string) error {
		events = append(events, "prepare:"+name)
		return nil
	}, func(name string, msg message.Message) error {
		if msg.Source != name {
			t.Fatalf("wrong source: name=%q message=%+v", name, msg)
		}
		events = append(events, "emit:"+name)
		emitted++
		if emitted == 4 {
			cancel()
		}
		return nil
	})
	want := []string{"prepare:first", "prepare:second", "measure:first", "emit:first", "measure:second", "emit:second", "measure:first", "emit:first", "measure:second", "emit:second"}
	if !errors.Is(err, context.Canceled) || !reflect.DeepEqual(events, want) {
		t.Fatalf("serial cycles: events=%q err=%v", events, err)
	}
}

func TestSerialSmokeFailureAndSkippedMeasurements(t *testing.T) {
	failure := errors.New("fixture failure")
	for _, stage := range []string{"prepare", "measure", "emit", "skip"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			measured, emitted := 0, 0
			runners := []probeRunner{
				{name: "first", once: func(context.Context) (message.Message, error) {
					measured++
					switch stage {
					case "measure":
						return message.Message{}, failure
					case "skip":
						return message.Message{}, probeutil.ErrSkipCycle
					}
					return message.Message{Source: "first"}, nil
				}},
				{name: "second", once: func(context.Context) (message.Message, error) {
					measured++
					return message.Message{Source: "second"}, nil
				}},
			}
			err := runSerialSmokeProbes(ctx, SmokeSchedule{Step: time.Millisecond}, runners, func(string) error {
				if stage == "prepare" {
					return failure
				}
				return nil
			}, func(name string, _ message.Message) error {
				emitted++
				if stage == "emit" {
					return failure
				}
				if name == "second" {
					cancel()
				}
				return nil
			})
			if stage == "skip" {
				if !errors.Is(err, context.Canceled) || measured != 2 || emitted != 1 {
					t.Fatalf("skip fabricated/stopped cycle: measured=%d emitted=%d err=%v", measured, emitted, err)
				}
			} else if !errors.Is(err, failure) || measured > 1 || emitted > 1 {
				t.Fatalf("failure continued cycle: measured=%d emitted=%d err=%v", measured, emitted, err)
			}
		})
	}
}

func TestSerialSmokeCancellationBeforeFirstMeasurement(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	err := runSerialSmokeProbes(ctx, SmokeSchedule{Step: time.Hour}, []probeRunner{{name: "first", once: func(context.Context) (message.Message, error) {
		called = true
		return message.Message{}, nil
	}}}, func(string) error {
		called = true
		return nil
	}, func(string, message.Message) error { return nil })
	if called || !errors.Is(err, context.Canceled) {
		t.Fatalf("measurement after cancellation: called=%v err=%v", called, err)
	}
}

func TestAshtrayProbeWithNoOutputsStillRuns(t *testing.T) {
	dir := t.TempDir()
	binary, marker := filepath.Join(dir, "fping"), filepath.Join(dir, "measured")
	script := "#!/bin/sh\nprintf run >> '" + marker + "'\nprintf '127.0.0.1 : 1 2 3\\n' >&2\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Probes: []fping.Probe{{Name: "empty", Command: binary, Hosts: []string{"127.0.0.1"}, Count: 3, Period: 10, Interval: time.Second}},
		ProbeOutputs: map[string][]string{"empty": {}}, Limit: 10}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done, ready := make(chan error, 1), make(chan struct{})
	go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("runtime: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("runtime did not stop")
		}
	}()
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatalf("no-output probe rejected: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("startup timed out")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no-output probe did not measure")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
