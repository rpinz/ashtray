package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/app"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestPerlConfigRefreshPreservesQueue(t *testing.T) {
	for _, blockDelivery := range []bool{false, true} {
		t.Run(fmt.Sprintf("blocked_%v", blockDelivery), func(t *testing.T) {
			dir := t.TempDir()
			ping, local, secret := filepath.Join(dir, "fping"), filepath.Join(dir, "config"), filepath.Join(dir, "secret")
			script := "#!/bin/sh\nfor host do :; done\ncase \"$host\" in second.example) value=2;; *) value=1;; esac\nprintf '%s : %s\\n' \"$host\" \"$value\" >&2\n"
			text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ local
host = localhost
`, filepath.Join(dir, "data"), ping)
			for path, data := range map[string]string{ping: script, local: text, secret: "secret\n"} {
				mode := os.FileMode(0600)
				if path == ping {
					mode = 0700
				}

				if err := os.WriteFile(path, []byte(data), mode); err != nil {
					t.Fatal(err)
				}
			}
			var blocked atomic.Bool
			blocked.Store(blockDelivery)
			received := make(chan string, 64)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					http.Error(w, "bad request", http.StatusBadRequest)
					return
				}
				select {
				case received <- r.FormValue("data"):
				default:
				}
				if blocked.Load() {
					http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
					return
				}
				_, _ = fmt.Fprintln(w, "OK")
			}))
			defer server.Close()
			first := smokeping.PerlSenderConfiguration{Generation: 100, Assignments: []smokeping.SenderAssignment{{
				Path: "site", Pings: 1, Config: &smokeping.SenderProbeConfig{Host: "first.example", Probe: "FPing", Step: 1, MinIntervalMillis: 10},
			}}}
			second := smokeping.PerlSenderConfiguration{Generation: 101, Assignments: []smokeping.SenderAssignment{{
				Path: "site", Pings: 1, Config: &smokeping.SenderProbeConfig{Host: "second.example", Probe: "FPing", Step: 1, MinIntervalMillis: 10},
			}}}
			cfg, err := app.LoadSmokePingPerlSenderConfiguration(dir, local, "agent1", first)
			if err != nil {
				t.Fatal(err)
			}
			configureLegacySmokeSender(&cfg, server.URL, "agent1", secret)
			output, err := smokeping.NewSlaveOutput(context.Background(), *cfg.SmokeSlave)
			if err != nil {
				t.Fatal(err)
			}
			if err := output.AcceptPerlSenderConfig(first); err != nil {
				t.Fatal(err)
			}
			var changed atomic.Bool
			var attempts atomic.Int32
			fetch := func(_ context.Context, generation int64) (*smokeping.PerlSenderConfiguration, error) {
				if changed.Load() && generation == 100 {
					attempts.Add(1)
					return &second, nil
				}
				return nil, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- runPerlConfigSender(ctx, cfg, first, local, "agent1", 50*time.Millisecond, fetch, nil) }()
			defer func() {
				cancel()
				if err := <-done; err != nil {
					t.Errorf("sender stopped: %v", err)
				}
			}()
			select {
			case data := <-received:
				if !strings.Contains(data, ":0.001") {
					t.Fatalf("unexpected first sample: %q", data)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("initial target did not submit")
			}
			changed.Store(true)
			if blockDelivery {
				deadline := time.Now().Add(2 * time.Second)
				for attempts.Load() < 3 && time.Now().Before(deadline) {
					time.Sleep(20 * time.Millisecond)
				}
				if attempts.Load() < 3 {
					t.Fatal("refresh was not retried")
				}
				data, err := os.ReadFile(filepath.Join(dir, "ashtray-smokeping-slave.spool"))
				if err != nil {
					t.Fatal(err)
				}
				var spool struct {
					Generation int64             `json:"perl_config_generation"`
					Records    []json.RawMessage `json:"records"`
				}
				if err := json.Unmarshal(data, &spool); err != nil || spool.Generation != 100 || len(spool.Records) == 0 {
					t.Fatalf("unsafe update changed the retained spool: %v", err)
				}
				blocked.Store(false)
			}
			deadline := time.After(8 * time.Second)
			for {
				select {
				case data := <-received:
					if strings.Contains(data, ":0.002") {
						return
					}
				case <-deadline:
					t.Fatal("new target did not submit after queue drained")
				}
			}
		})
	}
}

func TestPerlDNSConfigRefresh(t *testing.T) {
	runPerlDNSConfigRefresh(t, false)
}

func TestPerlDNSForkConfigRefresh(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Perl fork scheduling requires Linux")
	}
	runPerlDNSConfigRefresh(t, true)
}

func runPerlDNSConfigRefresh(t *testing.T, fork bool) {
	t.Helper()
	dir := t.TempDir()
	dig, local, secret := filepath.Join(dir, "dig"), filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	script := "#!/bin/sh\ncase \"$2\" in second.example) value=2;; *) value=1;; esac\nprintf 'Query time: %s msec\\n' \"$value\"\n"
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ DNS
binary = %s
*** Targets ***
probe = DNS
+ local
host = localhost
`, filepath.Join(dir, "data"), dig)
	for path, data := range map[string]string{dig: script, local: text, secret: "secret\n"} {
		mode := os.FileMode(0600)
		if path == dig {
			mode = 0700
		}
		if err := os.WriteFile(path, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	received := make(chan string, 64)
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
	config := func(generation int, lookup string) smokeping.PerlSenderConfiguration {
		t.Helper()
		forkSettings := ""
		if fork {
			forkSettings = fmt.Sprintf(",'forks'=>%d,'timeout'=>1", 102-generation)
		}
		wire := fmt.Sprintf(`$VAR1 = {
 '__last'=>%d,'General'=>{},'Database'=>{'step'=>1,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'DNS'=>{'binary'=>'/remote/dig'%s}},
 'Targets'=>{'probe'=>'DNS','site'=>{'host'=>'127.0.0.1','lookup'=>'%s'}}
};`, generation, forkSettings, lookup)
		value, err := smokeping.DecodePerlSenderConfig(wire)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	first, second := config(100, "first.example"), config(101, "second.example")
	cfg, err := app.LoadSmokePingPerlSenderConfiguration(dir, local, "agent1", first)
	if err != nil {
		t.Fatal(err)
	}
	configureLegacySmokeSender(&cfg, server.URL, "agent1", secret)
	output, err := smokeping.NewSlaveOutput(context.Background(), *cfg.SmokeSlave)
	if err != nil {
		t.Fatal(err)
	}
	if err := output.AcceptPerlSenderConfig(first); err != nil {
		t.Fatal(err)
	}
	var changed atomic.Bool
	fetch := func(_ context.Context, generation int64) (*smokeping.PerlSenderConfiguration, error) {
		if changed.Load() && generation == 100 {
			return &second, nil
		}
		return nil, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runPerlConfigSender(ctx, cfg, first, local, "agent1", 50*time.Millisecond, fetch, nil) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("sender stopped: %v", err)
		}
	}()
	deadline := time.After(8 * time.Second)
	for {
		select {
		case data := <-received:
			if strings.Contains(data, ":0.001") {
				changed.Store(true)
			}
			if changed.Load() && strings.Contains(data, ":0.002") {
				return
			}
		case <-deadline:
			t.Fatal("DNS assignment refresh did not change submitted measurements")
		}
	}
}
