package rrd

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestSmokeLastRaw(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to a real rrdtool executable")
	}
	cfg := SmokeConfig{BaseDir: t.TempDir(), Command: command, Filename: "target.rrd", Step: 10,
		Pings: 3, Archives: []string{"RRA:AVERAGE:0.5:1:100"}}
	output, err := NewSmoke(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, exists, err := output.LastRaw(context.Background(), cfg.Filename); err != nil || exists {
		t.Fatalf("missing RRD: exists=%v err=%v", exists, err)
	}
	timestamp := time.Now().Unix()
	values := []string{"U", "1", "0.02", "0.01", "0.02", "U"}
	if err := output.UpdateRaw(timestamp, values); err != nil {
		t.Fatal(err)
	}
	last, raw, exists, err := output.LastRaw(context.Background(), cfg.Filename)
	if err != nil || !exists || last != timestamp || !reflect.DeepEqual(raw, values) {
		t.Fatalf("last raw: timestamp=%d raw=%v exists=%v err=%v", last, raw, exists, err)
	}
	cfg.Pings++
	incompatible, err := NewSmoke(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := incompatible.LastRaw(context.Background(), cfg.Filename); err == nil {
		t.Fatal("accepted incompatible ping count")
	}
}
