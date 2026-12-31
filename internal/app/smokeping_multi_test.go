package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSmokePingMultipleProbes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "smokeping.conf")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /usr/bin/fping
mininterval = .003
step = 10
pings = 5
+ FPing6
binary = /usr/bin/fping6
mininterval = .004
step = 20
pings = 4
blazemode = true
usestdout = true
*** Targets ***
probe = FPing
+ ipv4
host = localhost
+ ipv6
probe = FPing6
host = ::1
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Probes) != 2 || cfg.Probes[0].Command != "/usr/bin/fping" || cfg.Probes[0].Count != 5 || cfg.Probes[0].Interval.Seconds() != 10 || cfg.Probes[0].SmokeOptions.Protocol != "" ||
		*cfg.Probes[0].SmokeOptions.MinIntervalMillis != 3 || cfg.Probes[1].Command != "/usr/bin/fping6" ||
		cfg.Probes[1].Count != 4 || cfg.Probes[1].Interval.Seconds() != 20 || cfg.Probes[1].SmokeOptions.Protocol != "6" || !cfg.Probes[1].SmokeOptions.BlazeMode || !cfg.Probes[1].SmokeOptions.UseStdout || *cfg.Probes[1].SmokeOptions.MinIntervalMillis != 4 {
		t.Fatalf("unexpected native probes: %#v", cfg.Probes)
	}
	for _, probe := range cfg.Probes {
		output := cfg.SmokeRRD[cfg.ProbeOutputs[probe.Name][1]]
		if output.Step != int(probe.Interval.Seconds()) || output.Pings != probe.Count {
			t.Fatalf("probe/RRD configuration mismatch: %#v %#v", probe, output)
		}
	}
}
