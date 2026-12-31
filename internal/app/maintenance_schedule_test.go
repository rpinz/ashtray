package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
	"golang.org/x/sys/unix"
)

func maintenanceTestConfig() Config {
	first, second := "site/a", "site/b"
	return Config{
		SmokeTargets: map[string]smokeping.SlaveTarget{
			smokeSourceID(first):  {Path: first, Host: "192.0.2.1"},
			smokeSourceID(second): {Path: second, Host: "192.0.2.2"},
		},
		SmokeTargetSlaves: map[string][]string{
			smokeSourceID(first):  {"agent1"},
			smokeSourceID(second): {"agent2"},
		},
		SmokeHasSlaveAssignments: true,
		SmokeMaster: &SmokeMasterConfig{Senders: []SmokeMasterSender{
			{Name: "agent1"}, {Name: "agent2"}, {Name: "unassigned"},
		}},
	}
}

func TestDecodeMaintenanceScheduleScopesOverlapAndLocalWildcard(t *testing.T) {
	input := `{
		"enabled": true,
		"windows": [
			{"id":"remote","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z",
			 "targets":["site/a"],"senders":["agent1"],"action":"suppress-notifications"},
			{"id":"all-sources","start":"2030-01-02T10:30:00Z","end":"2030-01-02T11:30:00Z",
			 "targets":["site/a"],"action":"pause-measurements"}
		]
	}`
	plan, err := DecodeMaintenanceSchedule(strings.NewReader(input), maintenanceTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2030, 1, 2, 10, 45, 0, 0, time.UTC)
	remote := plan.DecisionAt("site/a", "agent1", at)
	if !remote.SuppressNotifications || !remote.PauseMeasurements ||
		len(remote.ActiveWindows) != 2 || len(remote.Reconciliation) != 2 {
		t.Fatalf("overlapping remote windows were not combined: %#v", remote)
	}
	local := plan.DecisionAt("site/a", "", at)
	if local.SuppressNotifications || !local.PauseMeasurements {
		t.Fatalf("empty sender scope should match local measurements only for this window: %#v", local)
	}
	if decision := plan.DecisionAt("site/b", "agent1", at); decision.SuppressNotifications || decision.PauseMeasurements {
		t.Fatalf("scope leaked to another target: %#v", decision)
	}
}

func TestDecodeMaintenanceScheduleRejectsStrictAndInvalidInputs(t *testing.T) {
	base := `{"enabled":true,"windows":[{"id":"w","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z","targets":["site/a"],"senders":["agent1"],"action":"pause-measurements"}]}`
	tests := []struct {
		name, input, want string
	}{
		{"unknown top-level field", `{"enabled":true,"extra":1,"windows":[]}`, "unknown field"},
		{"unknown window field", strings.Replace(base, `"action":`, `"extra":1,"action":`, 1), "unknown field"},
		{"case-mismatched field", strings.Replace(base, `"enabled"`, `"Enabled"`, 1), "unknown field"},
		{"duplicate key", strings.Replace(base, `"enabled":true`, `"enabled":true,"enabled":false`, 1), "duplicate JSON field"},
		{"trailing document", base + ` {}`, "trailing"},
		{"missing timezone", strings.Replace(base, "2030-01-02T10:00:00Z", "2030-01-02T10:00:00", 1), "invalid start"},
		{"invalid start", strings.Replace(base, "2030-01-02T10:00:00Z", "bad-time", 1), "invalid start"},
		{"unknown target", strings.Replace(base, "site/a", "site/missing", 1), "unknown SmokePing target"},
		{"unknown sender", strings.Replace(base, "agent1", "unknown", 1), "unknown SmokePing sender"},
		{"sender not assigned to target", strings.Replace(base, "agent1", "agent2", 1), "not assigned"},
		{"sender not assigned to selected target", strings.Replace(base, "agent1", "unassigned", 1), "not assigned"},
		{"sender has no assignment", strings.Replace(strings.Replace(base, `"targets":["site/a"],`, "", 1), "agent1", "unassigned", 1), "no configured target assignment"},
		{"invalid action", strings.Replace(base, "pause-measurements", "pause-everything", 1), "invalid action"},
		{"end before start", strings.Replace(base, "2030-01-02T11:00:00Z", "2030-01-02T09:00:00Z", 1), "end must be after start"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := DecodeMaintenanceSchedule(strings.NewReader(test.input), maintenanceTestConfig())
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want substring %q", err, test.want)
			}
		})
	}
}

func TestDecodeMaintenanceScheduleRequiresBoundedInputAndWindowCount(t *testing.T) {
	tooLarge := strings.NewReader(strings.Repeat(" ", maxMaintenanceScheduleBytes+1))
	if _, err := DecodeMaintenanceSchedule(tooLarge, maintenanceTestConfig()); err == nil ||
		!strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized schedule: %v", err)
	}
	input := `{"enabled":false,"windows":[` + strings.Repeat(`{"id":"w","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z","action":"pause-measurements"},`, maxAppMaintenanceWindows) +
		`{"id":"last","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z","action":"pause-measurements"}]}`
	if _, err := DecodeMaintenanceSchedule(strings.NewReader(input), maintenanceTestConfig()); err == nil ||
		!strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("too many windows: %v", err)
	}
}

func TestDecodeMaintenanceScheduleReloadIsDeterministic(t *testing.T) {
	input := `{"enabled":true,"windows":[{"id":"window","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z","targets":["site/a"],"senders":["agent1"],"action":"pause-measurements"}]}`
	cfg := maintenanceTestConfig()
	first, err := DecodeMaintenanceSchedule(strings.NewReader(input), cfg)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := DecodeMaintenanceSchedule(strings.NewReader(input), cfg)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2030, 1, 2, 10, 30, 0, 0, time.UTC)
	if left, right := first.DecisionAt("site/a", "agent1", at), reloaded.DecisionAt("site/a", "agent1", at); !reflect.DeepEqual(left, right) {
		t.Fatalf("same schedule/config changed after reload: %#v != %#v", left, right)
	}
}

func TestDecodeMaintenanceScheduleValidatesSenderAgainstSlaveConfig(t *testing.T) {
	cfg := maintenanceTestConfig()
	cfg.SmokeMaster = nil
	cfg.SmokeSlave = &smokeping.SlaveConfig{SlaveName: "agent1"}
	input := `{"enabled":true,"windows":[{"id":"window","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z","targets":["site/a"],"senders":["agent1"],"action":"pause-measurements"}]}`
	plan, err := DecodeMaintenanceSchedule(strings.NewReader(input), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.DecisionAt("site/a", "agent1", time.Date(2030, 1, 2, 10, 30, 0, 0, time.UTC)).PauseMeasurements {
		t.Fatal("configured local sender scope did not match")
	}
}

func TestDecodeDisabledMaintenanceStillValidatesReferences(t *testing.T) {
	input := `{"enabled":false,"windows":[{"id":"window","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z","targets":["site/missing"],"action":"pause-measurements"}]}`
	if _, err := DecodeMaintenanceSchedule(strings.NewReader(input), maintenanceTestConfig()); err == nil {
		t.Fatal("disabled schedule bypassed target reference validation")
	}
	input = `{"enabled":false,"windows":[{"id":"window","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z","targets":["site/a"],"action":"pause-measurements"}]}`
	plan, err := DecodeMaintenanceSchedule(strings.NewReader(input), maintenanceTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	if decision := plan.DecisionAt("site/a", "", time.Date(2030, 1, 2, 10, 30, 0, 0, time.UTC)); decision.PauseMeasurements {
		t.Fatalf("disabled schedule had an effect: %#v", decision)
	}
}

func TestLoadMaintenanceScheduleAcceptsOwnerPrivateRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "maintenance.json")
	if err := os.WriteFile(path, []byte(`{"enabled":true,"windows":[{"id":"window","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z","targets":["site/a"],"action":"pause-measurements"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := LoadMaintenanceSchedule(path, maintenanceTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !plan.DecisionAt("site/a", "", time.Date(2030, 1, 2, 10, 30, 0, 0, time.UTC)).PauseMeasurements {
		t.Fatal("loaded schedule did not match configured target")
	}
}

func TestLoadMaintenanceScheduleRejectsUnsafeFileTypesAndPaths(t *testing.T) {
	root := t.TempDir()
	validData := []byte(`{"enabled":true,"windows":[{"id":"window","start":"2030-01-02T10:00:00Z","end":"2030-01-02T11:00:00Z","targets":["site/a"],"action":"pause-measurements"}]}`)
	regular := filepath.Join(root, "regular.json")
	if err := os.WriteFile(regular, validData, 0600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		path string
	}{
		{name: "final symlink", path: filepath.Join(root, "link.json")},
		{name: "directory", path: filepath.Join(root, "directory")},
		{name: "group and other access", path: filepath.Join(root, "public.json")},
		{name: "intermediate symlink", path: filepath.Join(root, "alias", "regular.json")},
	}
	if err := os.Symlink(regular, tests[0].path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(tests[1].path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tests[2].path, validData, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tests[2].path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := LoadMaintenanceSchedule(test.path, maintenanceTestConfig()); err == nil {
				t.Fatal("accepted unsafe schedule file")
			}
		})
	}
}

func TestLoadMaintenanceScheduleRejectsFIFOWithoutBlocking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "maintenance.fifo")
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := LoadMaintenanceSchedule(path, maintenanceTestConfig())
		result <- err
	}()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("accepted FIFO schedule")
		}
	case <-time.After(time.Second):
		t.Fatal("opening FIFO blocked")
	}
}

func TestLoadMaintenanceScheduleRejectsWritableAncestor(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "writable")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "maintenance.json")
	if err := os.WriteFile(path, []byte(`{"enabled":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadMaintenanceSchedule(path, maintenanceTestConfig()); err == nil {
		t.Fatal("accepted writable ancestor without sticky protection")
	}
	if err := os.Chmod(dir, os.ModeSticky|0777); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadMaintenanceSchedule(path, maintenanceTestConfig()); err != nil {
		t.Fatalf("rejected sticky owner-controlled ancestor: %v", err)
	}
}

func TestLoadMaintenanceScheduleRejectsForeignOwner(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("changing file owner requires root")
	}
	path := filepath.Join(t.TempDir(), "foreign.json")
	if err := os.WriteFile(path, []byte(`{"enabled":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(path, 1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadMaintenanceSchedule(path, maintenanceTestConfig()); err == nil {
		t.Fatal("accepted maintenance schedule owned by another user")
	}
}
