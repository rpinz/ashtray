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

func TestPerlQstatForkRuntime(t *testing.T) {
	dir := t.TempDir()
	events := filepath.Join(dir, "events")
	t.Setenv("FORK_QSTAT_EVENTS", events)
	binary := filepath.Join(dir, "qstat")
	script := `#!/bin/sh
for arg do host="$arg"; done
echo "start $host $*" >> "$FORK_QSTAT_EVENTS"
case "$host" in 127.0.0.3:*) sleep 0.15;; esac
echo "end $host" >> "$FORK_QSTAT_EVENTS"
printf '<ping>9</ping>\n'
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
+ Qstat
binary = %s
*** Targets ***
probe = Qstat
+ local
host = localhost
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	wire := `$VAR1 = {
 '__last'=>100, 'General'=>{},
 'Database'=>{'step'=>1,'pings'=>1,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'Qstat'=>{'binary'=>'/remote/untrusted','forks'=>2,'timeout'=>3,'game'=>'q3s','port'=>27970}},
 'Targets'=>{'probe'=>'Qstat','a'=>{'host'=>'127.0.0.1'},'b'=>{'host'=>'127.0.0.2'},'c'=>{'host'=>'127.0.0.3'}}
};`
	remote, err := smokeping.DecodePerlSenderConfig(wire)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", remote)
	if err != nil || len(cfg.perlForkBatches) != 1 {
		t.Fatalf("Qstat fork bootstrap: %v", err)
	}
	var runners []probeRunner
	for _, probe := range cfg.SmokeQstatProbes {
		if probe.Command != binary {
			t.Fatal("Qstat did not retain the sender-local binary")
		}
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	batches, _, err := bindPerlForkBatches(cfg.perlForkBatches, runners)
	if err != nil || len(batches) != 1 || batches[0].timeout != 4*time.Second {
		t.Fatalf("Qstat fork binding: %v", err)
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
	firstA := strings.Index(text, "start 127.0.0.1:27970 ")
	lastB := strings.Index(text, "end 127.0.0.2:27970\n")
	lastC := strings.Index(text, "end 127.0.0.3:27970\n")
	if len(received) != 3 || firstA < 0 || lastB < 0 || lastC < 0 || lastB > firstA || lastC > firstA ||
		strings.Count(text, " -timeout 3 -q3s ") != 3 || strings.Contains(text, "untrusted") {
		t.Fatalf("Qstat local binary, fork barrier, or emission failed: %+v\n%s", received, text)
	}
	for _, msg := range received {
		if len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != float64(9) {
			t.Fatalf("Qstat measurement was not emitted successfully: %+v", msg)
		}
	}
}
