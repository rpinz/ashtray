package smokeping

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestRawLogRejectsNonRegularStorage(t *testing.T) {
	for _, kind := range []string{"directory", "fifo", "blocked-parent"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			cfg := RawLogConfig{Base: filepath.Join(dir, "target"), Format: "%F", Source: "s", Host: "h", Pings: 1}
			stamp := time.Date(2024, 1, 2, 12, 0, 0, 0, time.Local).Unix()
			filename := cfg.Base + ".2024-01-02.csv"
			switch kind {
			case "directory":
				if err := os.Mkdir(filename, 0700); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				if err := unix.Mkfifo(filename, 0600); err != nil {
					t.Fatal(err)
				}
			case "blocked-parent":
				if err := os.WriteFile(cfg.Base, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
				cfg.Base = filepath.Join(cfg.Base, "target")
			}
			rawlog, err := NewRawLog(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if err := rawlog.EmitRaw(stamp, []string{"U", "0", "0.001", "0.001"}); err == nil || !strings.Contains(err.Error(), "rawlog") {
				t.Fatalf("storage failure was not explicit: %v", err)
			}
			if kind == "blocked-parent" {
				data, err := os.ReadFile(filepath.Join(dir, "target"))
				if err != nil || string(data) != "keep" {
					t.Fatalf("storage failure modified parent: %q, %v", data, err)
				}
			}
		})
	}
}

func TestRawLogPermissionsAndStoppedBackupRestore(t *testing.T) {
	dir := t.TempDir()
	cfg := RawLogConfig{Base: filepath.Join(dir, "target~agent"), Format: "%F", Source: "remote", Host: "h", Pings: 1}
	stamp := time.Date(2024, 1, 2, 12, 0, 0, 0, time.Local).Unix()
	rawlog, err := NewRawLog(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := rawlog.EmitRaw(stamp, []string{"U", "0", "0.001000", "0.001000"}); err != nil {
		t.Fatal(err)
	}
	filename := cfg.Base + ".2024-01-02.csv"
	info, err := os.Stat(filename)
	if err != nil || info.Mode().Perm()&0600 != 0600 || info.Mode().Perm()&0137 != 0 {
		t.Fatalf("new rawlog permissions: %v, %v", info, err)
	}
	original, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(dir, "backup.csv")
	if err := os.WriteFile(backup, original, info.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filename); err != nil {
		t.Fatal(err)
	}
	snapshot, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, snapshot, info.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	restored, err := NewRawLog(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.EmitRaw(stamp+1, []string{"U", "1", "U", "U"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filename)
	if err != nil || !bytes.HasPrefix(data, original) || bytes.Count(data, []byte{'\n'}) != 2 ||
		!bytes.HasSuffix(data, []byte("\tU\t1\tU\tU\n")) {
		t.Fatalf("restore did not preserve received records: %q, %v", data, err)
	}
	if err := os.Chmod(filename, 0660); err != nil {
		t.Fatal(err)
	}
	if err := restored.EmitRaw(stamp+2, []string{"U", "0", "0", "0"}); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(filename)
	if err != nil || info.Mode().Perm() != 0660 {
		t.Fatalf("append changed existing operator permissions: %v, %v", info, err)
	}
}
