package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSmokePingFPing6Config(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "smokeping.conf")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing6
binary = /usr/bin/fping6
*** Targets ***
probe = FPing6
+ local
host = ::1
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Probes) != 1 || cfg.Probes[0].SmokeOptions.Protocol != "6" || cfg.Probes[0].Hosts[0] != "::1" {
		t.Fatalf("unexpected native FPing6 probe: %#v", cfg.Probes)
	}
}
