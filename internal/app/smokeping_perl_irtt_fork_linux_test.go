//go:build linux

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestPerlIRTTForkRuntime(t *testing.T) {
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	t.Setenv("FORK_IRTT_ARGS", args)
	binary := filepath.Join(dir, "irtt")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$FORK_IRTT_ARGS"
printf '{"round_trips":[{"lost":"false","delay":{"rtt":9000000}}]}\n'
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
+ IRTT
binary = %s
*** Targets ***
probe = IRTT
+ local
host = localhost
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	wire := `$VAR1 = {
 '__last'=>100, 'General'=>{},
 'Database'=>{'step'=>1,'pings'=>1,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'IRTT'=>{'binary'=>'/remote/untrusted','forks'=>2,'timeout'=>5,'metric'=>'rtt','interval'=>0.25}},
 'Targets'=>{'probe'=>'IRTT','site'=>{'host'=>'127.0.0.1','dscp'=>'0x2e','fill'=>'rand'}}
};`
	remote, err := smokeping.DecodePerlSenderConfig(wire)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", remote)
	if err != nil || len(cfg.perlForkBatches) != 1 || len(cfg.SmokeIRTTProbes) != 1 ||
		cfg.SmokeIRTTProbes[0].Command != binary {
		t.Fatalf("IRTT fork bootstrap: %v", err)
	}
	probe := cfg.SmokeIRTTProbes[0]
	batches, _, err := bindPerlForkBatches(cfg.perlForkBatches, []probeRunner{{probe.Name, probe.Run, probe.Once}})
	if err != nil || len(batches) != 1 {
		t.Fatalf("IRTT fork binding: %v", err)
	}
	var result message.Message
	if err := batches[0].runCycle(context.Background(), func(_ string, msg message.Message) error {
		result = msg
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(args)
	if err != nil || !strings.Contains(string(data), "client -i 0.25s") ||
		!strings.Contains(string(data), "--dscp=0x2e --fill=rand") ||
		len(result.Data) != 1 || result.Data[0]["loss"] != float64(0) || result.Data[0]["median"] != float64(9) {
		t.Fatalf("IRTT arguments or measurement incorrect: %s %+v %v", data, result, err)
	}
}
