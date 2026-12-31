package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeFPingProcessTimeoutPropagation(t *testing.T) {
	for _, kind := range []string{"FPing", "FPing6", "RemoteFPing"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			local, sender, args := filepath.Join(dir, "local"), filepath.Join(dir, "sender"), filepath.Join(dir, "args")
			t.Setenv("FPING_TIMEOUT_ARGS", args)
			script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$FPING_TIMEOUT_ARGS\"\nexec sleep 10\n"
			for _, path := range []string{local, sender} {
				if err := os.WriteFile(path, []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
			}
			extra := ""
			if kind == "RemoteFPing" {
				extra = "rbinary = /usr/bin/fping\nrhost = example.com\n"
			}
			config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ %s
binary = %s
%stimeout = 1.5
process_timeout = .1
*** Slaves ***
secrets = secrets
+ agent1
display_name = Agent
color = 112233
++ override
Probes.%s.binary = %s
*** Targets ***
probe = %s
slaves = agent1
+ target
host = localhost
`, filepath.Join(dir, "data"), kind, local, extra, kind, sender, kind)
			path := filepath.Join(dir, "config")
			if err := os.WriteFile(path, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			localCfg, err := LoadSmokePingConfig(dir, path)
			if err != nil {
				t.Fatal(err)
			}
			senderCfg, err := LoadSmokePingSenderConfig(dir, path, nil, "agent1")
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				name, command string
				cfg           Config
			}{{"local", local, localCfg}, {"sender", sender, senderCfg}} {
				t.Run(tc.name, func(t *testing.T) {
					if len(tc.cfg.Probes) != 1 || tc.cfg.Probes[0].Command != tc.command || tc.cfg.Probes[0].ProcessTimeout != 100*time.Millisecond {
						t.Fatalf("probe configuration: %+v", tc.cfg.Probes)
					}
					msg, err := tc.cfg.Probes[0].Once(context.Background())
					if !errors.Is(err, context.DeadlineExceeded) || len(msg.Data) != 0 {
						t.Fatalf("timeout: %#v %v", msg, err)
					}
					data, err := os.ReadFile(args)
					if err != nil || !strings.Contains(string(data), "-t1500\n") {
						t.Fatalf("per-packet timeout argument: %q, %v", data, err)
					}
				})
			}
		})
	}
}

func TestNativeFPingTimeoutRetriesInRuntime(t *testing.T) {
	for _, senderMode := range []bool{false, true} {
		t.Run(fmt.Sprint(senderMode), func(t *testing.T) {
			dir := t.TempDir()
			command, marker := filepath.Join(dir, "fping"), filepath.Join(dir, "started")
			t.Setenv("FPING_TIMEOUT_MARKER", marker)
			script := "#!/bin/sh\nif [ ! -f \"$FPING_TIMEOUT_MARKER\" ]; then\n  : > \"$FPING_TIMEOUT_MARKER\"\n  printf 'localhost : - - -\\n' >&2\n  exec sleep 10\nfi\nprintf 'localhost : 1 - 2\\n' >&2\nexit 1\n"
			if err := os.WriteFile(command, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
process_timeout = .1
*** Slaves ***
secrets = secrets
+ agent1
display_name = Agent
color = 112233
*** Targets ***
probe = FPing
slaves = agent1
+ target
host = localhost
`, filepath.Join(dir, "data"), command)
			path := filepath.Join(dir, "config")
			if err := os.WriteFile(path, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			var cfg Config
			var err error
			if senderMode {
				cfg, err = LoadSmokePingSenderConfig(dir, path, nil, "agent1")
			} else {
				cfg, err = LoadSmokePingConfig(dir, path)
			}
			if err != nil {
				t.Fatal(err)
			}
			source := smokeSourceID("target")
			cfg.SmokeRRD = nil
			cfg.SmokeTargetSlaves = nil
			cfg.ProbeOutputs[source] = []string{"vodka"}
			cfg.SmokeSchedules[source] = SmokeSchedule{Step: time.Second, Offset: time.Duration((time.Now().UnixNano() + int64(400*time.Millisecond)) % int64(time.Second))}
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
					t.Errorf("runtime: %v", err)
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
			waitUntil := func(test func() bool) {
				t.Helper()
				deadline := time.Now().Add(5 * time.Second)
				for !test() {
					select {
					case err := <-done:
						done <- err
						t.Fatalf("runtime stopped: %v", err)
					default:
					}
					if time.Now().After(deadline) {
						t.Fatal("timed out waiting for runtime")
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			waitUntil(func() bool { _, err := os.Stat(marker); return err == nil })
			time.Sleep(250 * time.Millisecond)
			endpoint := "http://" + listener.Addr().String() + "/graph_data?source=" + url.QueryEscape(source+".targets") + "&targets=all"
			readGraph := func() string {
				response, err := (&http.Client{Timeout: time.Second}).Get(endpoint)
				if err != nil {
					return ""
				}
				defer response.Body.Close()
				data, _ := io.ReadAll(response.Body)
				return string(data)
			}
			if graph := readGraph(); strings.Contains(graph, `"loss"`) {
				t.Fatalf("timed-out cycle emitted data: %s", graph)
			}
			waitUntil(func() bool { return strings.Contains(readGraph(), `"loss":0.3333333333333333`) })
		})
	}
}
