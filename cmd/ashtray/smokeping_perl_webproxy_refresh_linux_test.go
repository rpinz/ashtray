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

func TestPerlWebProxyForkConfigRefresh(t *testing.T) {
	requests := make(chan string, 64)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case requests <- r.UserAgent():
		default:
		}
		_, _ = fmt.Fprint(w, "BLOCKED")
	}))
	defer target.Close()
	dir := t.TempDir()
	local, secret := filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ WebProxyFilter
deny_re = LOCAL
*** Targets ***
probe = WebProxyFilter
+ local
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(local, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	delivered := make(chan struct{}, 64)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		select {
		case delivered <- struct{}{}:
		default:
		}
		_, _ = fmt.Fprintln(w, "OK")
	}))
	defer receiver.Close()
	config := func(generation int, agent string) smokeping.PerlSenderConfiguration {
		t.Helper()
		wire := fmt.Sprintf(`$VAR1 = {
 '__last'=>%d,'General'=>{},'Database'=>{'step'=>1,'pings'=>1,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'WebProxyFilter'=>{'forks'=>%d,'timeout'=>2,'deny_re'=>'BLOCKED','min_interval'=>0,'useragent'=>'%s'}},
 'Targets'=>{'probe'=>'WebProxyFilter','site'=>{'host'=>'%s'}}
};`, generation, 102-generation, agent, strings.TrimPrefix(target.URL, "http://"))
		value, err := smokeping.DecodePerlSenderConfig(wire)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	first, second := config(100, "first-agent"), config(101, "second-agent")
	cfg, err := app.LoadSmokePingPerlSenderConfiguration(dir, local, "agent1", first)
	if err != nil {
		t.Fatal(err)
	}
	configureLegacySmokeSender(&cfg, receiver.URL, "agent1", secret)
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
	firstRequest, firstDelivery, secondRequest := false, false, false
	for {
		select {
		case agent := <-requests:
			if agent == "first-agent" {
				firstRequest = true
			} else if agent == "second-agent" {
				secondRequest = true
			}
		case <-delivered:
			if firstRequest && !changed.Load() {
				firstDelivery = true
				changed.Store(true)
			} else if firstDelivery && secondRequest {
				return
			}
		case <-deadline:
			t.Fatalf("WebProxyFilter refresh incomplete: first request=%v delivery=%v second request=%v", firstRequest, firstDelivery, secondRequest)
		}
	}
}
