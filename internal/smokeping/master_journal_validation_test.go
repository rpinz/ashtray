package smokeping

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMasterJournalRejectsUnsafeFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "journal")
	master := &Master{name: "agent1", journalFile: path}
	if err := os.WriteFile(path, []byte("bad"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := master.loadJournal(); err == nil || !strings.Contains(err.Error(), "owner-only") {
		t.Fatalf("accepted non-private journal: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := master.loadJournal(); err == nil {
		t.Fatal("followed journal symlink")
	}
}

func TestMasterJournalRejectsInvalidCheckpoints(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "journal")
	master := &Master{name: "agent1", journalFile: path}
	for _, progress := range []string{"2\n", "1\n1\n", "1\n\n", "invalid\n"} {
		header := `{"version":1,"sender":"agent1","data":"/site\t1\tU:0:1:1","count":1,"targets":{}}` + "\n"
		if err := os.WriteFile(path, []byte(header+progress), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := master.loadJournal(); err == nil || !strings.Contains(err.Error(), "checkpoint") {
			t.Errorf("accepted invalid checkpoints %q: %v", progress, err)
		}
	}
}
