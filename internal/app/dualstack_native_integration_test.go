package app

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setNativeDualStackFile(t *testing.T, path, setting string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.Replace(string(data), "*** General ***", "*** General ***\ndualstack_file = "+setting, 1))
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestNativeDualStackFileTranslationAndOptOut(t *testing.T) {
	base := dualStackAppFixture(t)
	dir := base.RuntimeDir
	path := filepath.Join(dir, "smokeping.conf")
	pairs := filepath.Join(dir, "pairs")
	if err := os.Mkdir(pairs, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(pairs, "dualstack.json")
	if err := os.WriteFile(file, []byte(dualStackFixtureJSON), 0600); err != nil {
		t.Fatal(err)
	}
	without, err := LoadSmokePingConfig(dir, path)
	if err != nil || len(without.SmokeDualStackComparisons) != 0 {
		t.Fatalf("comparison file was discovered without opt-in: %#v %v", without.SmokeDualStackComparisons, err)
	}
	setNativeDualStackFile(t, path, "pairs/dualstack.json")
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil || len(cfg.SmokeDualStackComparisons) != 1 {
		t.Fatalf("configured comparison file not translated: %#v %v", cfg.SmokeDualStackComparisons, err)
	}
	if cfg.SmokeDualStackComparisons[0].IPv6.Sender != "agent6" {
		t.Fatalf("native display name replaced sender identity: %#v", cfg.SmokeDualStackComparisons)
	}
	// Paths are relative to the main native config, not the runtime home.
	otherHome := t.TempDir()
	cfg, err = LoadSmokePingConfig(otherHome, path)
	if err != nil || len(cfg.SmokeDualStackComparisons) != 1 {
		t.Fatalf("comparison file resolved against runtime home: %v", err)
	}
	if _, err := LoadSmokePingConfigFiltered(dir, path, []string{"/Network/v4$"}); err == nil {
		t.Fatal("configured pair silently accepted a filtered-out target")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSmokePingConfig(dir, path); err == nil || !strings.Contains(err.Error(), "General.dualstack_file") {
		t.Fatalf("missing opt-in file not reported as native configuration error: %v", err)
	}
	sender, err := LoadSmokePingSenderConfig(dir, path, nil, "agent6")
	if err != nil || len(sender.SmokeDualStackComparisons) != 0 {
		t.Fatalf("sender attempted to load master-only comparisons: %#v %v", sender.SmokeDualStackComparisons, err)
	}
}

func TestNativeDualStackFileSafeResolution(t *testing.T) {
	for _, name := range []string{"final symlink", "directory symlink", "oversized", "invalid JSON", "directory"} {
		t.Run(name, func(t *testing.T) {
			cfg := dualStackAppFixture(t)
			dir := cfg.RuntimeDir
			path := filepath.Join(dir, "smokeping.conf")
			switch name {
			case "final symlink":
				outside := filepath.Join(t.TempDir(), "outside.json")
				if err := os.WriteFile(outside, []byte(dualStackFixtureJSON), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(dir, "pairs.json")); err != nil {
					t.Fatal(err)
				}
				setNativeDualStackFile(t, path, "pairs.json")
			case "directory symlink":
				outside := t.TempDir()
				if err := os.WriteFile(filepath.Join(outside, "pairs.json"), []byte(dualStackFixtureJSON), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(dir, "linked")); err != nil {
					t.Fatal(err)
				}
				setNativeDualStackFile(t, path, "linked/pairs.json")
			case "oversized", "invalid JSON":
				data := "{"
				if name == "oversized" {
					data = dualStackFixtureJSON + strings.Repeat(" ", dualStackFileLimit)
				}
				if err := os.WriteFile(filepath.Join(dir, "pairs.json"), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
				setNativeDualStackFile(t, path, "pairs.json")
			case "directory":
				if err := os.Mkdir(filepath.Join(dir, "pairs.json"), 0700); err != nil {
					t.Fatal(err)
				}
				setNativeDualStackFile(t, path, "pairs.json")
			}
			if _, err := LoadSmokePingConfig(dir, path); err == nil || !strings.Contains(err.Error(), "General.dualstack_file") {
				t.Fatalf("unsafe file resolution accepted (%s): %v", name, err)
			}
		})
	}
}

func TestNativeDualStackExampleIsOptional(t *testing.T) {
	dir := t.TempDir()
	example := filepath.Join("..", "..", "examples", "go_dualstack")
	configData, err := os.ReadFile(filepath.Join(example, "smokeping.conf"))
	if err != nil {
		t.Fatal(err)
	}
	pairData, err := os.ReadFile(filepath.Join(example, "pairs.json"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "smokeping.conf")
	if err := os.WriteFile(path, configData, 0600); err != nil {
		t.Fatal(err)
	}
	disabled, err := LoadSmokePingConfig(dir, path)
	if err != nil || len(disabled.SmokeDualStackComparisons) != 0 {
		t.Fatalf("example enabled comparisons by default: %#v %v", disabled.SmokeDualStackComparisons, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pairs.json"), pairData, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(configData), "# dualstack_file = pairs.json", "dualstack_file = pairs.json", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	enabled, err := LoadSmokePingConfig(dir, path)
	if err != nil || len(enabled.SmokeDualStackComparisons) != 1 {
		t.Fatalf("optional example cannot enable comparison: %#v %v", enabled.SmokeDualStackComparisons, err)
	}
	if len(enabled.Probes) != len(disabled.Probes) || len(enabled.SmokeRRD) != len(disabled.SmokeRRD) ||
		enabled.SmokeDualStackComparisons[0].IPv4.Address != "127.0.0.1" ||
		enabled.SmokeDualStackComparisons[0].IPv6.Address != "::1" {
		t.Fatal("enabling comparison changed measurements or selected different addresses")
	}
}

func TestNativeDualStackRuntimeOptInAuthenticatedHistory(t *testing.T) {
	base := dualStackAppFixture(t)
	dir := base.RuntimeDir
	path := filepath.Join(dir, "smokeping.conf")
	if err := os.WriteFile(filepath.Join(dir, "pairs.json"), []byte(dualStackFixtureJSON), 0600); err != nil {
		t.Fatal(err)
	}
	setNativeDualStackFile(t, path, "pairs.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(data), "hide = yes", "hide = no")), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	rrdCommand := dualStackRRDCommand(t)
	for name, store := range cfg.SmokeRRD {
		store.Command = rrdCommand
		cfg.SmokeRRD[name] = store
	}
	probeCommand := filepath.Join(dir, "fping-fixture")
	if err := os.WriteFile(probeCommand, []byte("#!/bin/sh\nprintf '192.0.2.1 : 10 10 10\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for i := range cfg.Probes {
		cfg.Probes[i].Command = probeCommand
	}
	cfg.DashboardAuthFile = filepath.Join(dir, "dashboard.credentials")
	if err := os.WriteFile(cfg.DashboardAuthFile, []byte("viewer:fixture-password\n"), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done, ready := make(chan error, 1), make(chan struct{})
	go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("runtime shutdown: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("runtime fixture did not stop after cancellation")
		}
	})
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatalf("runtime failed before ready: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("runtime fixture startup timeout")
	}
	transport := &http.Transport{}
	client := &http.Client{Timeout: 3 * time.Second, Transport: transport}
	t.Cleanup(transport.CloseIdleConnections)
	endpoint := "http://" + listener.Addr().String()
	comparisonPath := "/smoke-dualstack?source=" + cfg.SmokeDualStackComparisons[0].Source + "&group=targets&range=1h&until=1700000100"
	for _, path := range []string{"/", "/fragments/targets", comparisonPath} {
		for _, authorized := range []bool{false, true} {
			request, err := http.NewRequest(http.MethodGet, endpoint+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if authorized {
				request.SetBasicAuth("viewer", "fixture-password")
			}
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			body := string(data)
			if !authorized {
				if response.StatusCode != http.StatusUnauthorized || strings.Contains(body, "IPv6") {
					t.Fatalf("comparison leaked without authentication: %d %s", response.StatusCode, body)
				}
				continue
			}
			if response.StatusCode != http.StatusOK {
				t.Fatalf("authenticated %s: %d %s", path, response.StatusCode, body)
			}
			if path != comparisonPath {
				if !strings.Contains(body, "Compare IPv4 / IPv6 history") {
					t.Fatalf("native comparison not discoverable: %s", body)
				}
				continue
			}
			for _, want := range []string{
				"Sender: local", "Sender: agent6",
				`data-family="IPv4" data-state="measured"`,
				`data-family="IPv6" data-state="loss"`,
				"Latest loss: 0.0%", "Latest loss: 100.0%", "Latest median: 10.00 ms",
			} {
				if !strings.Contains(body, want) {
					t.Fatalf("missing native runtime comparison result %q: %s", want, body)
				}
			}
		}
	}
}
