package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/app"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestAutoConfigRefreshKeepsLocalSettings(t *testing.T) {
	for _, tc := range []struct {
		probe, options string
	}{
		{"Curl", "urlformat = https://%host%/local-path?token=sender-only\nrequire_zero_status = yes\n"},
		{"EchoPingHttp", "url = /local-path?token=sender-only\n"},
		{"EchoPingPlugin", "plugin = local-path?token=sender-only\n"},
	} {
		t.Run(tc.probe, func(t *testing.T) {
			dir := t.TempDir()
			binary, local, secret := filepath.Join(dir, "curl"), filepath.Join(dir, "config"), filepath.Join(dir, "secret")
			script := "#!/bin/sh\ncase \"$*\" in *local-path*token=sender-only*) ;; *) exit 1;; esac\ncase \"$*\" in *second.example*) time=0.002;; *) time=0.001;; esac\nprintf 'Time: %s DNS time: 0.000 Redirect time: 0.000\\n' \"$time\"\n"
			if tc.probe != "Curl" {
				script = "#!/bin/sh\ncase \"$*\" in *local-path*token=sender-only*) ;; *) exit 1;; esac\ncase \"$*\" in *second.example*) time=0.002;; *) time=0.001;; esac\ncount=0\nwhile [ \"$#\" -gt 0 ]; do\ncase \"$1\" in -n) count=\"$2\"; shift;; esac\nshift\ndone\nwhile [ \"$count\" -gt 0 ]; do\nprintf 'Elapsed time: %s seconds\\n' \"$time\"\ncount=$((count - 1))\ndone\n"
			}
			text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ %s
binary = %s
*** Targets ***
probe = %s
+ site
host = localhost
%s`, filepath.Join(dir, "data"), tc.probe, binary, tc.probe, tc.options)
			for path, data := range map[string]string{binary: script, local: text, secret: "secret\n"} {
				mode := os.FileMode(0600)
				if path == binary {
					mode = 0700
				}
				if err := os.WriteFile(path, []byte(data), mode); err != nil {
					t.Fatal(err)
				}
			}
			received := make(chan string, 20)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					http.Error(w, "bad request", http.StatusBadRequest)
					return
				}
				select {
				case received <- r.FormValue("data"):
				default:
				}
				_, _ = fmt.Fprintln(w, "OK")
			}))
			defer server.Close()
			first := []smokeping.SenderAssignment{{Path: "site", Pings: 1, Config: &smokeping.SenderProbeConfig{
				Host: "first.example", Probe: tc.probe, Step: 1,
			}}}
			second := []smokeping.SenderAssignment{{Path: "site", Pings: 2, Config: &smokeping.SenderProbeConfig{
				Host: "second.example", Probe: tc.probe, Step: 1,
			}}}
			cfg, err := app.LoadSmokePingSenderBootstrap(dir, local, "agent1", first)
			if err != nil {
				t.Fatal(err)
			}
			configureLegacySmokeSender(&cfg, server.URL, "agent1", secret)
			var changed atomic.Bool
			fetch := func(context.Context) ([]smokeping.SenderAssignment, error) {
				if changed.Load() {
					return second, nil
				}
				return first, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- runAutoConfigSender(ctx, cfg, first, local, "agent1", 25*time.Millisecond, fetch, nil) }()
			defer func() {
				cancel()
				if err := <-done; err != nil {
					t.Errorf("sender stopped: %v", err)
				}
			}()
			select {
			case data := <-received:
				if !strings.Contains(data, ":0.001") {
					t.Fatalf("initial target: %q", data)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("initial target did not submit")
			}
			changed.Store(true)
			deadline := time.After(5 * time.Second)
			for {
				select {
				case data := <-received:
					if strings.Contains(data, ":0.002") {
						if strings.Count(data, ":0.002") != 3 {
							t.Fatalf("refresh did not apply new ping count: %q", data)
						}
						return
					}
				case <-deadline:
					t.Fatal("refreshed target did not submit")
				}
			}
		})
	}
}

func TestAutoConfigRefresh(t *testing.T) {
	for _, tc := range []struct {
		blockDelivery bool
		changeProbe   bool
	}{{false, false}, {true, false}, {false, true}, {true, true}} {
		t.Run(fmt.Sprintf("blocked_delivery_%v_change_probe_%v", tc.blockDelivery, tc.changeProbe), func(t *testing.T) {
			dir := t.TempDir()
			ping, local, secret := filepath.Join(dir, "fping"), filepath.Join(dir, "config"), filepath.Join(dir, "secret")
			dig := filepath.Join(dir, "dig")
			text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
+ DNS
binary = %s
*** Targets ***
probe = FPing
+ placeholder
host = localhost
`, filepath.Join(dir, "data"), ping, dig)
			for path, data := range map[string][]byte{
				ping: []byte("#!/bin/sh\nprintf 'localhost : 5\\n' >&2\n"),
				dig:  []byte("#!/bin/sh\nprintf 'Query time: 5 msec\\n'\n"), local: []byte(text), secret: []byte("secret\n"),
			} {
				mode := os.FileMode(0600)
				if path == ping || path == dig {
					mode = 0700
				}

				if err := os.WriteFile(path, data, mode); err != nil {
					t.Fatal(err)
				}
			}
			received := make(chan string, 20)
			var deliveryBlocked atomic.Bool
			deliveryBlocked.Store(tc.blockDelivery)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					http.Error(w, "bad request", http.StatusBadRequest)
					return
				}
				select {
				case received <- r.FormValue("data"):
				default:
				}
				if deliveryBlocked.Load() {
					http.Error(w, "offline", http.StatusServiceUnavailable)
					return
				}
				_, _ = fmt.Fprintln(w, "OK")
			}))
			defer server.Close()
			first := []smokeping.SenderAssignment{{Path: "first", Pings: 1, Config: &smokeping.SenderProbeConfig{Host: "localhost", Probe: "FPing", Step: 1, MinIntervalMillis: 10}}}
			second := []smokeping.SenderAssignment{{Path: "second", Pings: 1, Config: &smokeping.SenderProbeConfig{Host: "localhost", Probe: "FPing", Step: 1, MinIntervalMillis: 10}}}
			if tc.changeProbe {
				second = []smokeping.SenderAssignment{{Path: "second", Pings: 3, Config: &smokeping.SenderProbeConfig{
					Host: "localhost", Probe: "DNS", Step: 1, DNSLookup: "example.test", DNSServer: "localhost", DNSTimeout: time.Second,
				}}}
			}
			cfg, err := app.LoadSmokePingSenderBootstrap(dir, local, "agent1", first)
			if err != nil {
				t.Fatal(err)
			}
			configureLegacySmokeSender(&cfg, server.URL, "agent1", secret)
			var changed atomic.Bool
			refreshes := make(chan struct{}, 20)
			fetch := func(context.Context) ([]smokeping.SenderAssignment, error) {
				if changed.Load() {
					select {
					case refreshes <- struct{}{}:
					default:
					}
					return second, nil
				}
				return first, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- runAutoConfigSender(ctx, cfg, first, local, "agent1", 25*time.Millisecond, fetch, nil) }()
			defer func() {
				cancel()
				if err := <-done; err != nil {
					t.Errorf("sender stopped: %v", err)
				}
			}()
			select {
			case data := <-received:
				if !strings.HasPrefix(data, "/first\t") {
					t.Fatalf("unexpected first sample %q", data)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("first target did not submit")
			}
			changed.Store(true)
			if tc.blockDelivery {
				for i := 0; i < 3; i++ {
					select {
					case <-refreshes:
					case <-time.After(5 * time.Second):
						t.Fatal("configuration was not refreshed")
					}
				}
				select {
				case data := <-received:
					if strings.HasPrefix(data, "/second\t") {
						t.Fatalf("discarded queued first target: %q", data)
					}
				default:
				}
				deliveryBlocked.Store(false)
			}
			deadline := time.After(5 * time.Second)
			for {
				select {
				case data := <-received:
					if strings.HasPrefix(data, "/second\t") {
						return
					}
				case <-deadline:
					t.Fatal("new target did not submit after refresh")
				}
			}
		})
	}
}

func TestAutoConfigRefreshKeepsRunningUntilExecutableAvailable(t *testing.T) {
	dir := t.TempDir()
	ping, dig := filepath.Join(dir, "fping"), filepath.Join(dir, "dig")
	local, secret := filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
+ DNS
binary = %s
*** Targets ***
probe = FPing
+ placeholder
host = localhost
`, filepath.Join(dir, "data"), ping, dig)
	for path, data := range map[string][]byte{
		ping:  []byte("#!/bin/sh\nprintf 'localhost : 5\\n' >&2\n"),
		local: []byte(text), secret: []byte("secret\n"),
	} {
		mode := os.FileMode(0600)
		if path == ping {
			mode = 0700
		}
		if err := os.WriteFile(path, data, mode); err != nil {
			t.Fatal(err)
		}
	}
	received := make(chan string, 20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		received <- r.FormValue("data")
		_, _ = fmt.Fprintln(w, "OK")
	}))
	defer server.Close()
	first := []smokeping.SenderAssignment{{Path: "first", Pings: 1, Config: &smokeping.SenderProbeConfig{Host: "localhost", Probe: "FPing", Step: 1, MinIntervalMillis: 10}}}
	second := []smokeping.SenderAssignment{{Path: "second", Pings: 1, Config: &smokeping.SenderProbeConfig{
		Host: "localhost", Probe: "DNS", Step: 1, DNSLookup: "example.test", DNSServer: "localhost", DNSTimeout: time.Second,
	}}}
	cfg, err := app.LoadSmokePingSenderBootstrap(dir, local, "agent1", first)
	if err != nil {
		t.Fatal(err)
	}
	configureLegacySmokeSender(&cfg, server.URL, "agent1", secret)
	var changed atomic.Bool
	refreshes := make(chan struct{}, 20)
	fetch := func(context.Context) ([]smokeping.SenderAssignment, error) {
		if changed.Load() {
			select {
			case refreshes <- struct{}{}:
			default:
			}
			return second, nil
		}
		return first, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	stopped := make(chan struct{})
	go func() {
		done <- runAutoConfigSender(ctx, cfg, first, local, "agent1", 25*time.Millisecond, fetch, nil)
		close(stopped)
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("sender stopped: %v", err)
		}
	}()
	waitSample := func(prefix string) {
		t.Helper()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case data := <-received:
				if strings.HasPrefix(data, prefix) {
					return
				}
			case <-stopped:
				t.Fatal("sender stopped before the expected sample")
			case <-timer.C:
				t.Fatalf("no sample for %s", prefix)
			}
		}
	}
	waitSample("/first\t")
	changed.Store(true)
	for i := 0; i < 3; i++ {
		select {
		case <-refreshes:
		case <-stopped:
			t.Fatal("sender stopped on invalid refresh")
		case <-time.After(5 * time.Second):
			t.Fatal("configuration was not retried")
		}
	}
	waitSample("/first\t")
	if err := os.WriteFile(dig, []byte("#!/bin/sh\nprintf 'Query time: 5 msec\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	waitSample("/second\t")
}
