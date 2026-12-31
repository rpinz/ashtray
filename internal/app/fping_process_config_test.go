package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFpingProcessTimeoutConfiguration(t *testing.T) {
	for _, kind := range []string{"fping", "fping_mtr"} {
		for _, tc := range []struct {
			value string
			want  time.Duration
			bad   bool
		}{
			{"", 0, false},
			{"1500ms", 1500 * time.Millisecond, false},
			{"0s", 0, true},
			{"-1s", 0, true},
			{"true", 0, true},
			{"1000000000000d", 0, true},
		} {
			t.Run(kind+"/"+tc.value, func(t *testing.T) {
				dir := t.TempDir()
				config := "probes:\n  - name: probe\n    type: " + kind + "\n    host: example.com\n    groups: [{name: hosts, hosts: [example.com]}]\n    output: [vodka]\n"
				if tc.value != "" {
					config += "    process_timeout: " + tc.value + "\n"
				}

				config += "plugins:\n  - {name: vodka, type: vodka}\n"
				if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
					t.Fatal(err)
				}
				cfg, err := LoadConfig(dir)
				if tc.bad {
					if err == nil || !strings.Contains(err.Error(), "process_timeout") {
						t.Fatalf("expected validation error, got %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				for _, warning := range cfg.Warnings {
					if strings.Contains(warning, "process_timeout") {
						t.Fatalf("unexpected warning: %s", warning)
					}
				}
				var got time.Duration
				if kind == "fping" {
					got = cfg.Probes[0].ProcessTimeout
				} else {
					got = cfg.MTRProbes[0].ProcessTimeout
				}
				if got != tc.want {
					t.Fatalf("timeout %v, want %v", got, tc.want)
				}
			})
		}
	}
}

func TestMTRTracerouteTimeoutConfiguration(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  time.Duration
		bad   bool
	}{
		{"", 0, false},
		{"1500ms", 1500 * time.Millisecond, false},
		{"0s", 0, true},
		{"-1s", 0, true},
		{"true", 0, true},
		{"1000000000000d", 0, true},
	} {
		t.Run(tc.value, func(t *testing.T) {
			dir := t.TempDir()
			config := "probes:\n  - name: probe\n    type: fping_mtr\n    host: example.com\n    output: [vodka]\n"
			if tc.value != "" {
				config += "    traceroute_timeout: " + tc.value + "\n"
			}
			config += "plugins:\n  - {name: vodka, type: vodka}\n"
			if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(dir)
			if tc.bad {
				if err == nil || !strings.Contains(err.Error(), "traceroute_timeout") {
					t.Fatalf("expected validation error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.MTRProbes[0].TracerouteTimeout; got != tc.want {
				t.Fatalf("timeout %v, want %v", got, tc.want)
			}
			for _, warning := range cfg.Warnings {
				if strings.Contains(warning, "traceroute_timeout") {
					t.Fatalf("unexpected warning: %s", warning)
				}
			}
		})
	}
}

func TestConfiguredFpingProcessTimeout(t *testing.T) {
	dir := t.TempDir()
	command := filepath.Join(dir, "fping")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nexec sleep 10\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := "probes:\n  - name: probe\n    type: fping\n    command: " + command +
		"\n    process_timeout: 100ms\n    groups: [{name: hosts, hosts: [example.com]}]\n    output: [vodka]\nplugins:\n  - {name: vodka, type: vodka}\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if msg, err := cfg.Probes[0].Once(context.Background()); !errors.Is(err, context.DeadlineExceeded) || len(msg.Data) != 0 {
		t.Fatalf("configured timeout: %#v %v", msg, err)
	}
}
