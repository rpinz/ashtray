//go:build linux

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestPerlCurlForkRuntime(t *testing.T) {
	for _, family := range []string{"Curl", "AnotherCurl"} {
		t.Run(family, func(t *testing.T) {
			dir := t.TempDir()
			events := filepath.Join(dir, "events")
			t.Setenv("FORK_CURL_EVENTS", events)
			binary := filepath.Join(dir, "curl")
			script := `#!/bin/sh
for arg do url="$arg"; done
echo "start $url $*" >> "$FORK_CURL_EVENTS"
case "$url" in */127.0.0.3) sleep 0.15;; esac
echo "end $url" >> "$FORK_CURL_EVENTS"
printf 'Time: 0.010 DNS time: 0.001 Redirect time: 0.000\n'
printf 'Total: 0.010 DNS: 0.001 Redirect: 0.000 Connect: 0.002 Appconnect: 0.003 Pretransfert: 0.004 Starttransfert: 0.005\n'
`
			if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "config")
			local := fmt.Sprintf(`*** General ***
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
urlformat = http://local.invalid/%%host%%
timeout = 7
+ a
host = localhost
+ b
host = localhost
+ c
host = localhost
`, filepath.Join(dir, "data"), family, binary, family)
			if err := os.WriteFile(path, []byte(local), 0600); err != nil {
				t.Fatal(err)
			}
			wire := fmt.Sprintf(`$VAR1 = {
 '__last'=>100, 'General'=>{},
 'Database'=>{'step'=>1,'pings'=>1,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'%s'=>{'binary'=>'/remote/untrusted','forks'=>2,'timeout'=>1}},
 'Targets'=>{'probe'=>'%s','urlformat'=>'http://untrusted.invalid/%%host%%',
   'a'=>{'host'=>'127.0.0.1'},'b'=>{'host'=>'127.0.0.2'},'c'=>{'host'=>'127.0.0.3'}}
};`, family, family)
			remote, err := smokeping.DecodePerlSenderConfig(wire)
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", remote)
			if err != nil || len(cfg.perlForkBatches) != 1 {
				t.Fatalf("Curl fork bootstrap: %v", err)
			}
			var runners []probeRunner
			for _, probe := range cfg.SmokeCurlProbes {
				runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
			}
			batches, _, err := bindPerlForkBatches(cfg.perlForkBatches, runners)
			if err != nil || len(batches) != 1 || batches[0].timeout != 8*time.Second {
				t.Fatalf("Curl fork binding: %v", err)
			}
			received := make(map[string]message.Message)
			if err := batches[0].runCycle(context.Background(), func(name string, msg message.Message) error {
				received[name] = msg
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(events)
			if err != nil {
				t.Fatal(err)
			}
			text := string(data)
			firstA := strings.Index(text, "start http://local.invalid/127.0.0.1 ")
			lastB := strings.Index(text, "end http://local.invalid/127.0.0.2\n")
			lastC := strings.Index(text, "end http://local.invalid/127.0.0.3\n")
			if len(received) != 3 || firstA < 0 || lastB < 0 || lastC < 0 || lastB > firstA || lastC > firstA ||
				strings.Count(text, " -m 7 ") != 3 || strings.Contains(text, "untrusted") {
				t.Fatalf("Curl local controls, fork barrier, or emission failed: %+v\n%s", received, text)
			}
			for _, msg := range received {
				if len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
					t.Fatalf("Curl measurement was not emitted successfully: %+v", msg)
				}
			}
		})
	}
}
