//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package app

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestIncidentTraceLoaderRejectsSpecialFiles(t *testing.T) {
	dir := t.TempDir()
	symlink := filepath.Join(dir, "link")
	if err := os.Symlink("/dev/null", symlink); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{symlink, fifo} {
		if _, err := LoadIncidentTraceConfig(path, Config{}, "edge1"); err == nil {
			t.Fatalf("accepted non-regular file %s", path)
		}
	}
}
