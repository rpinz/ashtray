package extensions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolve(t *testing.T) {
	dir := t.TempDir()
	if _, err := Resolve("../plugin", []string{dir}); err == nil {
		t.Fatal("path traversal must be rejected")
	}
	if _, err := Resolve("missing", []string{dir}); err == nil {
		t.Fatal("missing plugin must be rejected")
	}
	path := filepath.Join(dir, "bad.so")
	if err := os.WriteFile(path, []byte("not a shared object"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewProbe(Instance{Type: "bad"}, []string{dir}); err == nil || !strings.Contains(err.Error(), "load plugin") {
		t.Fatalf("invalid plugin not rejected: %v", err)
	}
}
