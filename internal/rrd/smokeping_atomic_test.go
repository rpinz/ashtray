package rrd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRawRRDCreateFailureIsNotPublished(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	wrapper, flag := filepath.Join(dir, "rrdtool"), filepath.Join(dir, "fail")
	t.Setenv("ATOMIC_RRDTOOL", command)
	t.Setenv("ATOMIC_FAIL", flag)
	script := `#!/bin/sh
if [ "$1" = create ] && [ -f "$ATOMIC_FAIL" ]; then
  printf 'partial' > "$2"
  rm "$ATOMIC_FAIL"
  exit "$ATOMIC_FAIL_STATUS"
fi
exec "$ATOMIC_RRDTOOL" "$@"
`
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "target.rrd")
	store, err := NewSmoke(context.Background(), SmokeConfig{Command: wrapper, Filename: path, Step: 10, Pings: 1, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Unix() - 10
	values := []string{"U", "0", "0.01", "0.01"}
	for _, status := range []string{"1", "0"} {
		t.Setenv("ATOMIC_FAIL_STATUS", status)
		if err := os.WriteFile(flag, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.ApplyRaw(ts, values); err == nil {
			t.Fatalf("accepted partial RRD create with status %s", status)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("partial RRD was published: %v", err)
		}
	}
	if applied, err := store.ApplyRaw(ts, values); err != nil || !applied {
		t.Fatalf("retry failed: applied=%v err=%v", applied, err)
	}
	dirs, err := filepath.Glob(filepath.Join(dir, ".ashtray-rrd-*"))
	if err != nil || len(dirs) != 0 {
		t.Fatalf("temporary RRD directories left behind: %v (%v)", dirs, err)
	}
}
