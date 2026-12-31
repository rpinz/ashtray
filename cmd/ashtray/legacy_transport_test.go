package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/app"
)

func configureLegacySmokeSender(cfg *app.Config, masterURL, sender, secret string) {
	configureSmokeSender(cfg, masterURL, sender, secret)
	cfg.SmokeSlave.AllowProtocol2HTTP = true
}

func TestDynamicRegistrationCheckRequiresOptIn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "smokeping.conf")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ FPing
binary = /bin/true
*** Targets ***
probe = FPing
+ site
host = DYNAMIC/Xr4ilOzQ4PCOq3aQ0qbuaQ
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--smokeping-config", path, "--check"},
		{"--smokeping-config", path, "start", "--no-fork"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "--allow-legacy-dynamic-registration") {
			t.Fatalf("missing dynamic opt-in: %v", err)
		}
	}
	if err := run([]string{"--smokeping-config", path, "--allow-legacy-dynamic-registration", "--check"}); err != nil {
		t.Fatalf("opted-in check: %v", err)
	}
	binary := filepath.Join(dir, "ashtray")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, output)
	}
	start := exec.Command(binary, "--home", dir, "--smokeping-config", path,
		"--allow-legacy-dynamic-registration", "--dashboard-listen", "127.0.0.1:0", "start")
	if output, err := start.CombinedOutput(); err != nil {
		t.Fatalf("opted-in daemon start: %v: %s", err, output)
	}
	stop := exec.Command(binary, "--home", dir, "--smokeping-config", path, "stop")
	if output, err := stop.CombinedOutput(); err != nil {
		t.Fatalf("daemon stop: %v: %s", err, output)
	}
}

func TestProtocol2CLIRejectsPlaintextByDefault(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--smokeping-config", "unused", "--master-url", "http://example.test", "--slave-name", "agent", "--shared-secret", "secret", "start"}, "--allow-protocol2-http-sender"},
		{[]string{"--smokeping-config", "unused", "--receiver-listen", "127.0.0.1:0", "--receiver-peer", "agent=secret", "start"}, "--allow-protocol2-http-receiver"},
	} {
		if err := run(tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("expected %s error, got %v", tc.want, err)
		}
	}
}
