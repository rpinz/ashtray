//go:build linux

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

func TestPerlCurlForkConfigRefresh(t *testing.T) {
	for _, family := range []string{"Curl", "AnotherCurl"} {
		t.Run(family, func(t *testing.T) {
			dir := t.TempDir()
			binary, local, secret, events := filepath.Join(dir, "curl"), filepath.Join(dir, "config"), filepath.Join(dir, "secret"), filepath.Join(dir, "events")
			t.Setenv("FORK_CURL_REFRESH_EVENTS", events)
			script := `#!/bin/sh
for arg do url="$arg"; done
echo "$*" >> "$FORK_CURL_REFRESH_EVENTS"
case "$url" in */127.0.0.2) value=0.002;; *) value=0.001;; esac
printf 'Time: %s DNS time: 0.000 Redirect time: 0.000\n' "$value"
printf 'Total: %s DNS: 0.000 Redirect: 0.000 Connect: 0.000 Appconnect: 0.000 Pretransfert: 0.000 Starttransfert: 0.000\n' "$value"
`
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
urlformat = http://local.invalid/%%host%%
timeout = 7
`, filepath.Join(dir, "data"), family, binary, family)
			for path, data := range map[string]string{binary: script, local: text, secret: "secret\n"} {
				mode := os.FileMode(0600)
				if path == binary {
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
			config := func(generation int, host string) smokeping.PerlSenderConfiguration {
				t.Helper()
				wire := fmt.Sprintf(`$VAR1 = {
 '__last'=>%d,'General'=>{},'Database'=>{'step'=>1,'pings'=>1,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'%s'=>{'binary'=>'/remote/untrusted','forks'=>%d,'timeout'=>1}},
 'Targets'=>{'probe'=>'%s','site'=>{'host'=>'%s','urlformat'=>'http://untrusted.invalid/%%host%%','timeout'=>2}}
};`, generation, family, 102-generation, family, host)
				value, err := smokeping.DecodePerlSenderConfig(wire)
				if err != nil {
					t.Fatal(err)
				}
				return value
			}
			first, second := config(100, "127.0.0.1"), config(101, "127.0.0.2")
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
						args, err := os.ReadFile(events)
						if err != nil || strings.Contains(string(args), "untrusted") ||
							!strings.Contains(string(args), "-m 7 ") || !strings.Contains(string(args), "http://local.invalid/127.0.0.2") {
							t.Fatalf("refresh violated local Curl controls: %s (%v)", args, err)
						}
						return
					}
				case <-deadline:
					t.Fatal("Curl assignment refresh did not change submitted measurements")
				}
			}
		})
	}
}
