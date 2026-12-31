package app

import (
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSenderFreshnessUsesSenderSchedule(t *testing.T) {
	now := time.Now()
	cfg := Config{
		SmokeSenderConfigs: map[string]*smokeping.SenderProbeConfig{
			"router": {Probe: "FPing", Step: 10},
		},
		SmokeNativeSlaves: map[string]smokeping.NativeSlave{
			"edge": {ProbeStepOverrides: map[string]int{"FPing": 20}},
		},
		SmokeRRD: map[string]rrd.SmokeConfig{"rrd_router": {Step: 10}},
	}

	freshness, err := senderFreshness(cfg, "router", "edge", now)
	if err != nil {
		t.Fatal(err)
	}
	if got := freshness.Status(now.Add(31 * time.Second)); got != smokeping.SenderUnknown {
		t.Fatalf("sender override not used: %s", got)
	}
	if got := freshness.Status(now.Add(60 * time.Second)); got != smokeping.SenderStale {
		t.Fatalf("sender override boundary: %s", got)
	}
	cfg.SmokeSerialSchedule = &SmokeSchedule{Step: 5 * time.Second}
	freshness, err = senderFreshness(cfg, "router", "edge", now)
	if err != nil {
		t.Fatal(err)
	}
	if got := freshness.Status(now.Add(15 * time.Second)); got != smokeping.SenderStale {
		t.Fatalf("serial schedule not used: %s", got)
	}
}

func TestSenderFreshnessOverrideRespectsEffectiveInterval(t *testing.T) {
	now := time.Now()
	cfg := Config{
		SmokeSenderStaleAfter: 45 * time.Second,
		SmokeRRD:              map[string]rrd.SmokeConfig{"rrd_router": {Step: 10}},
	}
	freshness, err := senderFreshness(cfg, "router", "edge", now)
	if err != nil {
		t.Fatal(err)
	}
	if got := freshness.Status(now.Add(44 * time.Second)); got != smokeping.SenderUnknown {
		t.Fatalf("override grace: %s", got)
	}
	if got := freshness.Status(now.Add(45 * time.Second)); got != smokeping.SenderStale {
		t.Fatalf("override boundary: %s", got)
	}
	cfg.SmokeSenderStaleAfter = 9 * time.Second
	if _, err := senderFreshness(cfg, "router", "edge", now); err == nil {
		t.Fatal("accepted a threshold shorter than the effective interval")
	}
}
