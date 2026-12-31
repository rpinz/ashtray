package fping

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestRealSmokeMode(t *testing.T) {
	command := os.Getenv("REAL_FPING")
	if command == "" {
		t.Skip("set REAL_FPING to an fping executable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p := Probe{Name: "latency", Command: command, Hosts: []string{"127.0.0.1"}, Count: 2, Period: 20, Interval: time.Second, SmokeMode: true, SmokeMedian: true}
	msg, err := p.Once(ctx)
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["host"] != "127.0.0.1" || msg.Data[0]["cnt"] != 2 {
		t.Fatalf("real fping result: %#v: %v", msg, err)
	}
}
