package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunReadyReloadKeepsServing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	first := filepath.Join(dir, "first.yaml")
	second := filepath.Join(dir, "second.yaml")
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	makeLayout := func(n int) string {
		return fmt.Sprintf("layouts:\n  index: {type: index, grid: %dx2, graph: {config: multitarget, fit: 'yes', targets: all}}\n", n)
	}
	write(first, makeLayout(2))
	write(second, makeLayout(4))
	template, err := os.ReadFile("../../examples/custom_layout/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(dir, "fping")
	samples := filepath.Join(dir, "samples")
	script := fmt.Sprintf("#!/bin/sh\nprintf x >> %q\nprintf '8.8.8.8 : 2 4\\n' >&2\n", samples)
	if err := os.WriteFile(probe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	template = []byte(strings.Replace(string(template), "    interval: 3s", fmt.Sprintf("    command: %q\n    interval: 400ms", probe), 1))
	config := func(layout string) string {
		return strings.Replace(string(template), "examples/custom_layout/layouts.yaml", layout, 1)
	}
	write(path, config(first))
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 1)
	loaded := make(chan struct{}, 1)
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- RunReadyReload(ctx, listener, cfg, func() { close(ready) }, signals, func() (Config, error) {
			next, err := LoadConfig(dir)
			loaded <- struct{}{}
			return next, err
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
	client := &http.Client{Timeout: time.Second}
	waitLayout := func(n int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			resp, err := client.Get("http://" + addr + "/")
			if err == nil {
				body, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK && strings.Contains(string(body), fmt.Sprintf("--group-columns: %d", n)) {
					return
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("dashboard did not serve layout %d", n)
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
	waitLayout(2)
	write(path, "probes: [")
	trigger()
	waitLayout(2)
	faster := strings.Replace(config(second), "interval: 400ms", "interval: 30ms", 1)
	write(second, "invalid: [")
	write(path, faster)
	trigger()
	waitLayout(2)
	before, _ := os.ReadFile(samples)
	time.Sleep(250 * time.Millisecond)
	after, _ := os.ReadFile(samples)
	if len(after)-len(before) > 1 {
		t.Fatal("interval changed despite invalid replacement layout")
	}
	write(second, makeLayout(4))
	trigger()
	waitLayout(4)
	before, _ = os.ReadFile(samples)
	deadline := time.Now().Add(time.Second)
	for {
		after, _ = os.ReadFile(samples)
		if len(after)-len(before) >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("interval did not change with successful replacement layout")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
