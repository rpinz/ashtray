package app

import (
	"crypto/md5"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingSenderAssignments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 60
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /bin/true
*** Targets ***
probe = FPing
slaves = different-agent
nomasterpoll = yes
+ site
++ router
host = localhost
++ router2
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadSmokePingSenderAssignments(dir, path, "agent1", []smokeping.SenderAssignment{{Path: "site/router", Pings: 3}})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeTargets) != 1 || cfg.SmokeTargets[smokeSourceID("site/router")].Path != "site/router" || len(cfg.Probes) != 1 {
		t.Fatalf("incorrect assignment selection: targets=%+v probes=%+v", cfg.SmokeTargets, cfg.Probes)
	}
	for _, assignments := range [][]smokeping.SenderAssignment{
		nil,
		{{Path: "site/missing", Pings: 3}},
		{{Path: "site/router", Pings: 2}},
		{{Path: "site/router", Pings: 3}, {Path: "site/router", Pings: 3}},
	} {
		if _, err := LoadSmokePingSenderAssignments(dir, path, "agent1", assignments); err == nil {
			t.Errorf("accepted incompatible assignments %+v", assignments)
		}
	}
}

func TestSmokePingSenderAssignmentsRejectDynamicTarget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	sum := md5.Sum([]byte("secret"))
	config := fmt.Sprintf(`*** General ***
datadir = %s
dyndir = %s
*** Database ***
step = 60
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /bin/true
*** Targets ***
probe = FPing
+ dynamic
host = DYNAMIC/%s
`, filepath.Join(dir, "data"), filepath.Join(dir, "dynamic"), base64.RawStdEncoding.EncodeToString(sum[:]))
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadSmokePingSenderAssignments(dir, path, "agent1", []smokeping.SenderAssignment{{Path: "dynamic", Pings: 3}})
	if err == nil {
		t.Fatal("accepted dynamic sender assignment")
	}
}

func TestSmokePingSenderAssignmentsLocalSendEmail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 60
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ SendEmail
from = source@example.test
to = target@example.test
*** Targets ***
probe = SendEmail
+ mail
host = localhost
port = 2525
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingSenderAssignments(dir, path, "agent1", []smokeping.SenderAssignment{{Path: "mail", Pings: 3}})
	if err != nil || len(cfg.SmokeSendEmailProbes) != 1 || cfg.SmokeSendEmailProbes[0].Port != 2525 ||
		cfg.SmokeSendEmailProbes[0].Options.To != "target@example.test" {
		t.Fatalf("local SendEmail assignment: %+v (%v)", cfg.SmokeSendEmailProbes, err)
	}
}
