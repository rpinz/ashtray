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

func TestPerlEchoPingForkRuntime(t *testing.T) {
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	t.Setenv("FORK_ECHO_ARGS", args)
	binary := filepath.Join(dir, "echoping")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$FORK_ECHO_ARGS"
printf 'Elapsed time: 0.009 seconds\n'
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
+ EchoPing
binary = %s
*** Targets ***
probe = EchoPing
+ local
host = localhost
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	wire := `$VAR1 = {
 '__last'=>100, 'General'=>{},
 'Database'=>{'step'=>1,'pings'=>1,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'EchoPing'=>{'binary'=>'/remote/untrusted','forks'=>2,'timeout'=>1.25}},
 'Targets'=>{'probe'=>'EchoPing','site'=>{'host'=>'127.0.0.1','timeout'=>2.5,'priority'=>2}}
};`
	remote, err := smokeping.DecodePerlSenderConfig(wire)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", remote)
	if err != nil || len(cfg.perlForkBatches) != 1 || len(cfg.SmokeEchoPingProbes) != 1 ||
		cfg.SmokeEchoPingProbes[0].Command != binary {
		t.Fatalf("EchoPing fork bootstrap: %v", err)
	}
	probe := cfg.SmokeEchoPingProbes[0]
	batches, _, err := bindPerlForkBatches(cfg.perlForkBatches, []probeRunner{{probe.Name, probe.Run, probe.Once}})
	if err != nil || len(batches) != 1 || batches[0].timeout != 3500*time.Millisecond {
		t.Fatalf("fractional EchoPing fork deadline: %v", err)
	}
	lower, err := smokeping.DecodePerlSenderConfig(strings.Replace(wire, "'timeout'=>2.5", "'timeout'=>0.25", 1))
	if err != nil {
		t.Fatal(err)
	}
	lowerCfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", lower)
	if err != nil {
		t.Fatal(err)
	}
	lowerProbe := lowerCfg.SmokeEchoPingProbes[0]
	lowerBatches, _, err := bindPerlForkBatches(lowerCfg.perlForkBatches, []probeRunner{{lowerProbe.Name, lowerProbe.Run, lowerProbe.Once}})
	if err != nil || len(lowerBatches) != 1 || lowerBatches[0].timeout != 2250*time.Millisecond {
		t.Fatalf("probe-wide fractional EchoPing deadline: %v", err)
	}
	bad := lower.ForkControls["EchoPing"]
	bad.TimeoutSeconds = 1
	lower.ForkControls["EchoPing"] = bad
	if _, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", lower); err == nil {
		t.Fatal("accepted conflicting fork timeout representations")
	}
	var result message.Message
	if err := batches[0].runCycle(context.Background(), func(_ string, msg message.Message) error {
		result = msg
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(args)
	if err != nil || !strings.Contains(string(data), "-t 2.5") || !strings.Contains(string(data), "-p 2") ||
		len(result.Data) != 1 || result.Data[0]["loss"] != float64(0) || result.Data[0]["median"] != float64(9) {
		t.Fatalf("EchoPing arguments or measurement incorrect: %s %+v %v", data, result, err)
	}
}
