package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
)

func TestSmokeRestartDelay(t *testing.T) {
	now := time.Unix(100, 250000000)
	for _, tc := range []struct {
		last    int64
		delay   time.Duration
		wantErr bool
	}{
		{99, 0, false},
		{100, 750 * time.Millisecond, false},
		{101, 0, true},
	} {
		delay, err := smokeRestartDelay(now, tc.last)
		if delay != tc.delay || (err != nil) != tc.wantErr {
			t.Errorf("last=%d: delay=%v err=%v", tc.last, delay, err)
		}
	}
}

func TestSmokeRestartWaitCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitAfterSmokeTimestamp(ctx, time.Now().Unix()); err != context.Canceled {
		t.Fatalf("wait did not stop on cancellation: %v", err)
	}
}

func TestSmokeRestartSameSecond(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "fping")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf 'localhost : 1 2 3\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ target
host = localhost
`, filepath.Join(dir, "data{rrd}"), binary)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	source := smokeSourceID("target")
	name := "rrd_" + source
	rcfg := cfg.SmokeRRD[name]
	rcfg.Command = rrdtool
	cfg.SmokeRRD[name] = rcfg
	seedCfg := rcfg
	seedCfg.Filename = strings.NewReplacer("{{", "{", "}}", "}").Replace(rcfg.Filename)
	store, err := rrd.NewSmoke(context.Background(), seedCfg)
	if err != nil {
		t.Fatal(err)
	}
	first := time.Now().Unix()
	if err := store.UpdateRaw(first, []string{"U", "0", "0.002", "0.001", "0.002", "0.003"}); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, listener, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("runtime: %v", err)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		last, exists, err := store.LastUpdate(ctx, seedCfg.Filename)
		if err != nil {
			t.Fatal(err)
		}
		if exists && last > first {
			break
		}
		select {
		case err := <-done:
			done <- err
			t.Fatalf("runtime stopped after restart: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("restart did not record a new sample")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSmokeScheduleDelay(t *testing.T) {
	schedule := SmokeSchedule{Step: 10 * time.Second, Offset: 2500 * time.Millisecond}
	for _, tc := range []struct {
		now, want time.Duration
	}{
		{0, 2500 * time.Millisecond},
		{2500 * time.Millisecond, 10 * time.Second},
		{3 * time.Second, 9500 * time.Millisecond},
		{12 * time.Second, 500 * time.Millisecond},
	} {
		if got := smokeScheduleDelay(time.Unix(0, int64(tc.now)), schedule); got != tc.want {
			t.Errorf("delay at %s: %s, want %s", tc.now, got, tc.want)
		}
	}
}

func TestSmokeScheduleConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	config := fmt.Sprintf(`*** General ***
datadir = %s
offset = 25%%
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /bin/true
*** Targets ***
probe = FPing
+ first
host = localhost
+ second
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	want := SmokeSchedule{Step: 10 * time.Second, Offset: 2500 * time.Millisecond}
	for _, target := range []string{"first", "second"} {
		if got := cfg.SmokeSchedules[smokeSourceID(target)]; got != want {
			t.Errorf("schedule for %s: %+v", target, got)
		}
	}
	config = strings.Replace(config, "binary = /bin/true", "binary = /bin/true\noffset = 70%", 1)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadSmokePingConfig(dir, path)
	if err != nil || cfg.SmokeSchedules[smokeSourceID("first")].Offset != 7*time.Second {
		t.Fatalf("probe offset should override General: %+v (%v)", cfg.SmokeSchedules, err)
	}
	config = strings.Replace(config, "offset = 70%", "offset = random", 1)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	first, second := cfg.SmokeSchedules[smokeSourceID("first")], cfg.SmokeSchedules[smokeSourceID("second")]
	if first != second || first.Offset < 0 || first.Offset >= first.Step || first.Offset%time.Second != 0 {
		t.Fatalf("random probe offset should be shared and bounded: %+v, %+v", first, second)
	}
}

func TestSmokeScheduleRuntime(t *testing.T) {
	dir := t.TempDir()
	marker, command := filepath.Join(dir, "started"), filepath.Join(dir, "fping")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'run\\n' >> \"$SCHEDULE_MARKER\"\nprintf 'localhost : 1 1 1\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SCHEDULE_MARKER", marker)
	path := filepath.Join(dir, "config")
	config := fmt.Sprintf(`*** General ***
datadir = %s
offset = 0%%
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ target
host = localhost
`, filepath.Join(dir, "data"), command)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	source := smokeSourceID("target")
	step := 3 * time.Second
	offset := time.Duration((time.Now().UnixNano() + int64(2*time.Second)) % int64(step))
	cfg.SmokeSchedules[source] = SmokeSchedule{Step: step, Offset: offset}
	cfg.SmokeRRD = nil
	cfg.ProbeOutputs[source] = []string{"vodka"}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done, ready := make(chan error, 1), make(chan struct{})
	go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatalf("startup: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("startup timeout")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("probe started before its offset: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("scheduled probe did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(marker)
		if err == nil && strings.Count(string(data), "run\n") >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("probe did not repeat on its SmokePing schedule")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
