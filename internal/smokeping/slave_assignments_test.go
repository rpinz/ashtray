package smokeping

import (
	"reflect"
	"strings"
	"testing"
)

func TestInheritedSlaveAssignments(t *testing.T) {
	input := strings.Replace(minimalConfig, "probe = FPing", "probe = FPing\nslaves = agent1 agent2", 1)
	input = strings.Replace(input, "++ nested", "++ nested\nslaves = agent2", 1)
	input = strings.Replace(input, "+ site2", "+ site2\nslaves =", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}

	if !cfg.HasSlaveAssignments {
		t.Fatal("slave assignments not recorded")
	}
	want := [][]string{{"agent1", "agent2"}, {"agent2"}, {}}
	for i, target := range cfg.Targets {
		if !reflect.DeepEqual(target.Slaves, want[i]) {
			t.Errorf("%s slaves: %v, want %v", target.Path, target.Slaves, want[i])
		}
	}
	filtered, err := FilterTargetsForSender(cfg, "agent2")
	if err != nil || len(filtered.Targets) != 2 || filtered.Targets[1].Path != "site1/nested/server" {
		t.Fatalf("sender filter: %+v (%v)", filtered.Targets, err)
	}
	if _, err := FilterTargetsForSender(cfg, "agent3"); err == nil {
		t.Fatal("accepted sender without assigned targets")
	}
	for _, invalid := range []string{"agent1,agent2", "../agent", "agent1 agent1"} {
		bad := strings.Replace(minimalConfig, "probe = FPing", "probe = FPing\nslaves = "+invalid, 1)
		if _, err := Parse(strings.NewReader(bad)); err == nil {
			t.Fatalf("accepted invalid slaves %q", invalid)
		}
	}

}

func TestInheritedNoMasterPoll(t *testing.T) {
	input := strings.Replace(minimalConfig, "probe = FPing", "probe = FPing\nnomasterpoll = yes", 1)
	input = strings.Replace(input, "+ site2", "+ site2\nnomasterpoll = no", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Targets[0].NoMasterPoll || !cfg.Targets[1].NoMasterPoll || cfg.Targets[2].NoMasterPoll {
		t.Fatalf("unexpected nomasterpoll inheritance: %+v", cfg.Targets)
	}
	invalid := strings.Replace(input, "nomasterpoll = no", "nomasterpoll = maybe", 1)
	if _, err := Parse(strings.NewReader(invalid)); err == nil {
		t.Fatal("accepted invalid nomasterpoll")
	}
}
