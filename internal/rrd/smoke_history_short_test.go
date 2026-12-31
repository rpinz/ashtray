package rrd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestSmokeHistoryShortRangeWithCoarseArchive(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "host.rrd")
	now := time.Now().Unix()
	args := []string{"create", path, "--start", strconv.FormatInt(now-3600, 10), "--step", "300",
		"DS:uptime:GAUGE:600:0:U", "DS:loss:GAUGE:600:0:1", "DS:median:GAUGE:600:0:U",
		"DS:ping1:GAUGE:600:0:U", "RRA:AVERAGE:0.5:144:100"}
	if data, err := exec.Command(command, args...).CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v: %s", err, data)
	}
	output, err := NewSmoke(context.Background(), SmokeConfig{
		BaseDir: dir, Command: command, Filename: path, Step: 300, Pings: 1,
		Archives: []string{"RRA:AVERAGE:0.5:144:100"},
	})
	if err != nil {
		t.Fatal(err)
	}
	history, err := output.GetSmoke(context.Background(), path, now-1, now)
	if err != nil {
		t.Fatal(err)
	}
	if history.Step != 43200 || len(history.Points) < 2 {
		t.Fatalf("unexpected coarse archive history: %#v", history)
	}
}
