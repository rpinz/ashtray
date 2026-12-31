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

func TestPerlExternalForkConfigRefresh(t *testing.T) {
	for _, family := range []string{"Qstat", "SipSak", "IRTT", "EchoPing"} {
		t.Run(family, func(t *testing.T) {
			testPerlExternalForkConfigRefresh(t, family)
		})
	}
}

func testPerlExternalForkConfigRefresh(t *testing.T, family string) {
	t.Helper()
	dir := t.TempDir()
	binary, local, secret := filepath.Join(dir, "qstat"), filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	script := `#!/bin/sh
if [ "$1" = version ]; then printf 'irtt version: 0.9.0\n'; exit; fi
if [ "$1" = client ]; then
  printf '{"round_trips":[{"lost":"false","delay":{"rtt":1000000,"send":2000000}}]}\n'
  exit
fi
for arg do host="$arg"; done
case "$host" in *:27971) value=2;; *) value=1;; esac
printf '<ping>%s</ping>\n' "$value"
printf 'header\n** reply received after %s ms \n' "$value"
case " $* " in *" -p 2 "*) echo 'Elapsed time: 0.002 seconds';; *) echo 'Elapsed time: 0.001 seconds';; esac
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
+ local
host = localhost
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
	config := func(generation, port int) smokeping.PerlSenderConfiguration {
		t.Helper()
		probeOptions := fmt.Sprintf("'game'=>'q3s','port'=>%d", port)
		targetOptions := ""
		forkTimeout := "2"
		if family == "SipSak" {
			probeOptions = "'sipsak_timeout'=>2"
			targetOptions = fmt.Sprintf(",'port'=>%d", port)
		}
		if family == "IRTT" {
			probeOptions = "'interval'=>0.01"
			if generation == 101 {
				targetOptions = ",'metric'=>'send'"
			}
		}
		if family == "EchoPing" {
			forkTimeout = "1.5"
			probeOptions = "'waittime'=>0.1"
			if generation == 101 {
				targetOptions = ",'priority'=>2"
			}
		}
		wire := fmt.Sprintf(`$VAR1 = {
 '__last'=>%d,'General'=>{},'Database'=>{'step'=>1,'pings'=>1,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'%s'=>{'binary'=>'/remote/untrusted','forks'=>%d,'timeout'=>%s,%s}},
 'Targets'=>{'probe'=>'%s','site'=>{'host'=>'127.0.0.1'%s}}
};`, generation, family, 102-generation, forkTimeout, probeOptions, family, targetOptions)
		value, err := smokeping.DecodePerlSenderConfig(wire)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	first, second := config(100, 27970), config(101, 27971)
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
			t.Fatalf("%s assignment refresh did not change submitted measurements", family)
		}
	}
}
