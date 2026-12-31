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

func TestPerlLocalEchoForkConfigRefresh(t *testing.T) {
	for _, tc := range []struct{ family, local, remote, want string }{
		{"EchoPingHttp", "url = http://local.invalid/private", "'url'=>'http://remote.invalid/private'", "http://local.invalid/private"},
		{"EchoPingHttps", "url = http://local.invalid/private", "'url'=>'http://remote.invalid/private'", "http://local.invalid/private"},
		{"EchoPingIcp", "url = http://local.invalid/private", "'url'=>'http://remote.invalid/private'", "http://local.invalid/private"},
		{"EchoPingPlugin", "plugin = local-plugin", "'plugin'=>'remote-plugin'", "local-plugin"},
		{"EchoPingDNS", "dns_request = local.example", "'dns_request'=>'remote.example'", "local.example"},
		{"EchoPingLDAP", "ldap_request = local-filter", "'ldap_request'=>'remote-filter'", "local-filter"},
		{"EchoPingWhois", "whois_request = local.example", "'whois_request'=>'remote.example'", "local.example"},
	} {
		t.Run(tc.family, func(t *testing.T) {
			family := tc.family
			dir := t.TempDir()
			binary, local, secret, args := filepath.Join(dir, "echo"), filepath.Join(dir, "config"), filepath.Join(dir, "secret"), filepath.Join(dir, "args")
			t.Setenv("ECHO_REFRESH_ARGS", args)
			script := `#!/bin/sh
printf '%s\n' "$*" >> "$ECHO_REFRESH_ARGS"
value=0.001
for arg do
  case "$arg" in 127.0.0.2) value=0.002;; esac
done
printf 'Elapsed time: %s seconds\n' "$value"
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
timeout = 1.5
%s
`, filepath.Join(dir, "data"), family, binary, family, tc.local)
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
			config := func(generation int) smokeping.PerlSenderConfiguration {
				t.Helper()
				wire := fmt.Sprintf(`$VAR1 = {
 '__last'=>%d,'General'=>{},'Database'=>{'step'=>1,'pings'=>1,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'%s'=>{'binary'=>'/remote/echo','forks'=>%d,'timeout'=>9}},
 'Targets'=>{'probe'=>'%s','site'=>{'host'=>'127.0.0.%d',%s}}
};`, generation, family, 102-generation, family, generation-99, tc.remote)
				value, err := smokeping.DecodePerlSenderConfig(wire)
				if err != nil {
					t.Fatal(err)
				}
				return value
			}
			first, second := config(100), config(101)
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
						executed, err := os.ReadFile(args)
						if err != nil || !strings.Contains(string(executed), tc.want) ||
							strings.Contains(string(executed), "remote") {
							t.Fatalf("refresh lost sender-local request: %s (%v)", executed, err)
						}
						return
					}
				case <-deadline:
					t.Fatalf("%s assignment refresh did not change submitted measurements", family)
				}
			}
		})
	}
}
