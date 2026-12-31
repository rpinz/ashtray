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

func TestPerlSSHForkRefreshRejectsUnapprovedInitHost(t *testing.T) {
	dir := t.TempDir()
	events := filepath.Join(dir, "events")
	t.Setenv("FORK_SSH_REFRESH_EVENTS", events)
	binary, local, secret := filepath.Join(dir, "ssh-keyscan"), filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	script := `#!/bin/sh
for target do :; done
if [ "$2" = "rsa,ecdsa,ed25519" ]; then
  echo "init $target" >> "$FORK_SSH_REFRESH_EVENTS"
else
  echo "measure $target" >> "$FORK_SSH_REFRESH_EVENTS"
fi
printf '# %s SSH-2.0-test\n' "$target" >&2
`
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ SSH
binary = %s
*** Targets ***
probe = SSH
+ local
host = localhost
`, filepath.Join(dir, "data"), binary)
	for path, data := range map[string]string{binary: script, local: config, secret: "secret\n"} {
		mode := os.FileMode(0600)
		if path == binary {
			mode = 0700
		}
		if err := os.WriteFile(path, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	received := make(chan struct{}, 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		select {
		case received <- struct{}{}:
		default:
		}
		_, _ = fmt.Fprintln(w, "OK")
	}))
	defer server.Close()
	decode := func(generation int, host, initHost string) smokeping.PerlSenderConfiguration {
		t.Helper()
		wire := fmt.Sprintf(`$VAR1 = {
 '__last'=>%d,'General'=>{},'Database'=>{'step'=>1,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'SSH'=>{'binary'=>'/remote/keyscan','forks'=>2,'timeout'=>1,'init_host'=>'%s'}},
 'Targets'=>{'probe'=>'SSH','site'=>{'host'=>'%s'}}
};`, generation, initHost, host)
		result, err := smokeping.DecodePerlSenderConfig(wire)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := decode(100, "first.example", "127.0.0.1")
	invalid := decode(101, "second.example", "unapproved.example")
	valid := decode(102, "second.example", "127.0.0.1")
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
	var stage, attempts atomic.Int32
	fetch := func(_ context.Context, generation int64) (*smokeping.PerlSenderConfiguration, error) {
		if generation == 100 && stage.Load() == 1 {
			attempts.Add(1)
			return &invalid, nil
		}
		if generation == 100 && stage.Load() == 2 {
			return &valid, nil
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
	deadline := time.Now().Add(10 * time.Second)
	initialDeliveries, initialMeasurements := 0, 0
	for time.Now().Before(deadline) {
		select {
		case <-received:
			initialDeliveries++
		default:
		}
		data, _ := os.ReadFile(events)
		text := string(data)
		if stage.Load() == 0 && initialDeliveries > 0 && strings.Contains(text, "measure first.example\n") {
			initialMeasurements = strings.Count(text, "measure first.example\n")
			stage.Store(1)
		}
		if stage.Load() == 1 && attempts.Load() >= 3 && strings.Count(text, "measure first.example\n") > initialMeasurements {
			if strings.Contains(text, "unapproved.example") || strings.Contains(text, "measure second.example\n") {
				t.Fatalf("rejected initialization was used: %s", text)
			}
			stage.Store(2)
		}
		if stage.Load() == 2 && strings.Contains(text, "measure second.example\n") {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("SSH refresh incomplete: stage=%d attempts=%d", stage.Load(), attempts.Load())
}
