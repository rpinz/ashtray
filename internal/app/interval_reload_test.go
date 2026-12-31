package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReloadFpingIntervalsValidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	config := func(pluginInterval, probeInterval, count string) string {
		return fmt.Sprintf(`probes:
  - {name: ping, type: shared, interval: %s, count: %s, output: [metrics], groups: [{name: hosts, hosts: [localhost]}]}
plugins:
  - {name: shared, type: fping, interval: %s}
  - {name: metrics, type: prometheus, port: 0}
`, probeInterval, count, pluginInterval)
	}
	load := func(contents string) (Config, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return LoadConfig(dir)
	}
	initial, err := load(config("2s", "1s", "3"))
	if err != nil {
		t.Fatal(err)
	}
	next, err := load(config("4s", "250ms", "3"))
	if err != nil {
		t.Fatal(err)
	}
	intervals, err := validateReload(initial, next)
	if err != nil || intervals["ping"] != 250*time.Millisecond {
		t.Fatalf("interval update: %v, %v", intervals, err)
	}
	bad, err := load(config("4s", "250ms", "4"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validateReload(initial, bad); err == nil {
		t.Fatal("accepted simultaneous non-reloadable probe change")
	}
	zero, err := load(config("2s", "0s", "3"))
	if err == nil {
		_, err = validateReload(initial, zero)
	}
	if err == nil {
		t.Fatal("accepted zero interval")
	}
}

func TestReloadFpingIntervalWithoutDashboard(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	samples := filepath.Join(dir, "samples")
	probe := filepath.Join(dir, "fping")
	script := fmt.Sprintf("#!/bin/sh\nprintf x >> %q\nprintf 'localhost : 2 4\\n' >&2\n", samples)
	if err := os.WriteFile(probe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	config := func(interval, count string) string {
		return fmt.Sprintf(`probes:
  - {name: ping, type: fping, command: %q, interval: %s, count: %s, output: [metrics], groups: [{name: hosts, hosts: [localhost]}]}
plugins:
  - {name: metrics, type: prometheus, port: 0}
`, probe, interval, count)
	}
	write := func(contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(config("400ms", "3"))
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 1)
	loaded := make(chan struct{}, 1)
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- RunReadyReload(ctx, nil, cfg, func() { close(ready) }, signals, func() (Config, error) {
			cfg, err := LoadConfig(dir)
			loaded <- struct{}{}
			return cfg, err
		})
	}()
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
		t.Fatalf("runtime stopped before readiness: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("runtime did not become ready")
	}
	count := func() int {
		data, _ := os.ReadFile(samples)
		return len(data)
	}
	waitSamples := func(target int, timeout time.Duration) {
		t.Helper()
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			if count() >= target {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("got %d probe cycles, wanted %d", count(), target)
	}
	trigger := func() {
		t.Helper()
		signals <- os.Interrupt
		select {
		case <-loaded:
		case <-time.After(5 * time.Second):
			t.Fatal("reload was not processed")
		}
	}
	waitSamples(1, time.Second)
	write(config("30ms", "3"))
	trigger()
	waitSamples(5, time.Second)
	write(config("1s", "4"))
	trigger()
	start := count()
	waitSamples(start+3, 500*time.Millisecond)
	write(config("0s", "3"))
	trigger()
	start = count()
	waitSamples(start+3, 500*time.Millisecond)
}
