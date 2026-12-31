package rrd

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSmokeLastUpdate(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	cfg := SmokeConfig{BaseDir: dir, Command: command, Filename: "target.rrd", Step: 10, Pings: 3,
		Archives: []string{"RRA:AVERAGE:0.5:1:100"}}
	output, err := NewSmoke(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists, err := output.LastUpdate(context.Background(), "target.rrd"); err != nil || exists {
		t.Fatalf("missing RRD: exists=%v err=%v", exists, err)
	}
	ts := time.Now().Unix()
	if err := output.UpdateRaw(ts, []string{"U", "1", "0.02", "0.01", "0.02", "U"}); err != nil {
		t.Fatal(err)
	}
	last, exists, err := output.LastUpdate(context.Background(), "target.rrd")
	if err != nil || !exists || last != ts {
		t.Fatalf("last update: %d exists=%v err=%v", last, exists, err)
	}
	cfg.Pings = 4
	incompatible, err := NewSmoke(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := incompatible.LastUpdate(context.Background(), "target.rrd"); err == nil {
		t.Fatal("accepted incompatible RRD")
	}
}

func TestSmokeRawUpdate(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	output, err := NewSmoke(context.Background(), SmokeConfig{BaseDir: dir, Command: command,
		Filename: filepath.Join(dir, "site~agent.rrd"), Step: 10, Pings: 3,
		Archives: []string{"RRA:AVERAGE:0.5:1:100"}, CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Unix()
	values := []string{"U", "1", "0.02", "0.01", "0.02", "U"}
	if written, err := output.ApplyRaw(ts, values); err != nil || !written {
		t.Fatalf("first update: written=%v err=%v", written, err)
	}
	if written, err := output.ApplyRaw(ts, values); err != nil || written {
		t.Fatalf("identical retry: written=%v err=%v", written, err)
	}
	if err := output.UpdateRaw(ts, []string{"U", "0", "0.02", "0.01", "0.02", "0.03"}); err == nil {
		t.Fatal("accepted conflicting update")
	}
	if err := output.UpdateRaw(ts-1, values); err == nil {
		t.Fatal("accepted stale update")
	}
	if err := output.UpdateRaw(ts+1, values); err != nil {
		t.Fatalf("next update: %v", err)
	}
	precise := []string{"U", "1", "0.12345678901234567", "0.00000012345678901234567", "0.12345678901234567", "U"}
	if err := output.UpdateRaw(ts+2, precise); err != nil {
		t.Fatal(err)
	}
	if err := output.UpdateRaw(ts+2, precise); err != nil {
		t.Fatalf("precise identical retry: %v", err)
	}
}
