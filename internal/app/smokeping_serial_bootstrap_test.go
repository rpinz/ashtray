package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSerialSmokeSenderBootstrap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	input := fmt.Sprintf(`*** General ***
datadir = %s
concurrentprobes = no
offset = 25%%
*** Database ***
step = 60
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /bin/true
step = 2
offset = 50%%
*** Targets ***
probe = FPing
+ local
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	base := smokeping.SenderAssignment{Path: "remote/router", Pings: 3, Config: &smokeping.SenderProbeConfig{
		Host: "192.0.2.1", Probe: "FPing", Step: 60, Offset: "25%", Protocol: "4", MinIntervalMillis: 10,
	}}
	cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent", []smokeping.SenderAssignment{base})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SmokeSerialSchedule == nil || cfg.SmokeSerialSchedule.Step != time.Minute || cfg.SmokeSerialSchedule.Offset != 15*time.Second ||
		len(cfg.Probes) != 1 || cfg.Probes[0].Command != "/bin/true" || cfg.Probes[0].Interval != time.Minute {
		t.Fatalf("bootstrap lost sender-local serial scheduling: %+v", cfg)
	}
	for _, change := range []struct {
		name   string
		step   int
		offset string
	}{{"step", 30, "25%"}, {"phase", 60, "50%"}} {
		t.Run(change.name, func(t *testing.T) {
			settings := *base.Config
			settings.Step, settings.Offset = change.step, change.offset
			assignment := base
			assignment.Config = &settings
			if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent", []smokeping.SenderAssignment{assignment}); err == nil ||
				!strings.Contains(err.Error(), "schedule differs") {
				t.Fatalf("accepted incompatible serial assignment: %v", err)
			}
		})
	}
}
