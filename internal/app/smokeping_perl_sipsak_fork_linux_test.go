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

func TestPerlSipSakForkRuntime(t *testing.T) {
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	t.Setenv("FORK_SIPSAK_ARGS", args)
	binary := filepath.Join(dir, "sipsak")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$FORK_SIPSAK_ARGS"
printf 'header\n** reply received after 9 ms \n'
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
+ SipSak
binary = %s
*** Targets ***
probe = SipSak
+ local
host = localhost
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	wire := `$VAR1 = {
 '__last'=>100, 'General'=>{},
 'Database'=>{'step'=>1,'pings'=>1,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'SipSak'=>{'binary'=>'/remote/untrusted','forks'=>2,'timeout'=>5,'sipsak_timeout'=>2}},
 'Targets'=>{'probe'=>'SipSak','site'=>{'host'=>'127.0.0.1','user'=>'alice','port'=>5061}}
};`
	remote, err := smokeping.DecodePerlSenderConfig(wire)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", remote)
	if err != nil || len(cfg.perlForkBatches) != 1 || len(cfg.SmokeSipSakProbes) != 1 ||
		cfg.SmokeSipSakProbes[0].Command != binary {
		t.Fatalf("SipSak fork bootstrap: %v", err)
	}
	probe := cfg.SmokeSipSakProbes[0]
	batches, _, err := bindPerlForkBatches(cfg.perlForkBatches, []probeRunner{{probe.Name, probe.Run, probe.Once}})
	if err != nil || len(batches) != 1 {
		t.Fatalf("SipSak fork binding: %v", err)
	}
	var result message.Message
	if err := batches[0].runCycle(context.Background(), func(_ string, msg message.Message) error {
		result = msg
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(args)
	if err != nil || !strings.Contains(string(data), "-vv -A 1 -s sip:alice@127.0.0.1:5061") ||
		len(result.Data) != 1 || result.Data[0]["loss"] != float64(0) || result.Data[0]["median"] != float64(9) {
		t.Fatalf("SipSak arguments or measurement incorrect: %s %+v %v", data, result, err)
	}
}
