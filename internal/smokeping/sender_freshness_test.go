package smokeping

import (
	"testing"
	"time"
)

func TestSenderFreshnessMaintenanceRequiresPostWindowObservation(t *testing.T) {
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	f, err := NewSenderFreshness(start.Add(-time.Minute), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetMaintenanceWindow(start, end); err != nil {
		t.Fatal(err)
	}
	if !f.Observe(start.Add(-time.Second), start.Add(-time.Second)) || f.Status(start.Add(-time.Second)) != SenderFresh {
		t.Fatal("pre-window sample was not fresh")
	}
	for _, now := range []time.Time{start, end, end.Add(4 * time.Hour)} {
		if got := f.Status(now); got != SenderUnknown {
			t.Fatalf("maintenance status at %s = %s", now, got)
		}
	}
	after := end.Add(time.Second)
	if !f.Observe(after, after) || f.Status(after) != SenderFresh {
		t.Fatal("post-window observation did not establish freshness")
	}
}

func TestSenderFreshness(t *testing.T) {
	start := time.Unix(1_000, 0)
	f, err := NewSenderFreshness(start, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Status(start); got != SenderUnknown {
		t.Fatalf("initial status: %s", got)
	}
	if f.Observe(start.Add(-31*time.Second), start) || f.Observe(start.Add(time.Second), start) {
		t.Fatal("accepted old or future measurement")
	}
	if got := f.Status(start.Add(30 * time.Second)); got != SenderStale {
		t.Fatalf("startup grace boundary: %s", got)
	}
	now := start.Add(40 * time.Second)
	if !f.Observe(now.Add(-time.Second), now) || f.Observe(now.Add(-2*time.Second), now) {
		t.Fatal("expected a recent measurement and rejected out-of-order measurement")
	}
	if got := f.Status(now); got != SenderFresh {
		t.Fatalf("recent measurement: %s", got)
	}
	if got := f.Status(now.Add(-2 * time.Second)); got != SenderUnknown {
		t.Fatalf("clock earlier than accepted measurement: %s", got)
	}
	if got := f.Status(now.Add(29 * time.Second)); got != SenderStale {
		t.Fatalf("freshness boundary: %s", got)
	}
	if f.Observe(now.Add(-time.Second), now.Add(time.Minute)) {
		t.Fatal("old replay changed freshness")
	}
	if !f.Observe(now.Add(time.Minute), now.Add(time.Minute)) {
		t.Fatal("recent measurement did not recover")
	}
}

func TestSenderFreshnessRejectsInvalidConfiguration(t *testing.T) {
	for _, interval := range []time.Duration{0, -time.Second, time.Duration(1<<63 - 1)} {
		if _, err := NewSenderFreshness(time.Now(), interval); err == nil {
			t.Fatalf("accepted interval %v", interval)
		}
	}
	if _, err := NewSenderFreshness(time.Time{}, time.Second); err == nil {
		t.Fatal("accepted zero start")
	}
}

func TestSenderFreshnessThresholdOverride(t *testing.T) {
	start := time.Unix(1_000, 0)
	for _, interval := range []time.Duration{time.Nanosecond, MaxSenderFreshnessThreshold} {
		if _, err := NewSenderFreshnessWithThreshold(start, interval, interval); err != nil {
			t.Fatalf("interval-equal threshold %v: %v", interval, err)
		}
	}
	for _, threshold := range []time.Duration{10 * time.Second, MaxSenderFreshnessThreshold} {
		f, err := NewSenderFreshnessWithThreshold(start, 10*time.Second, threshold)
		if err != nil {
			t.Fatalf("threshold %v: %v", threshold, err)
		}
		if got := f.Status(start.Add(threshold - time.Nanosecond)); got != SenderUnknown {
			t.Fatalf("threshold %v: startup status before boundary = %s", threshold, got)
		}
		if got := f.Status(start.Add(threshold)); got != SenderStale {
			t.Fatalf("threshold %v: startup status at boundary = %s", threshold, got)
		}
		now := start.Add(threshold)
		if f.Observe(now.Add(-threshold), now) || !f.Observe(now, now) {
			t.Fatalf("threshold %v: incorrect sample acceptance", threshold)
		}
		if got := f.Status(now.Add(threshold - time.Nanosecond)); got != SenderFresh {
			t.Fatalf("threshold %v: status before expiry = %s", threshold, got)
		}
		if got := f.Status(now.Add(threshold)); got != SenderStale {
			t.Fatalf("threshold %v: status at expiry = %s", threshold, got)
		}
	}
	// The upper bound applies to overrides, not the existing 3*interval default.
	if _, err := NewSenderFreshness(start, MaxSenderFreshnessThreshold); err != nil {
		t.Fatalf("default threshold changed: %v", err)
	}
}

func TestSenderFreshnessThresholdRejectsInvalidConfiguration(t *testing.T) {
	start := time.Unix(1_000, 0)
	for _, tc := range []struct {
		name                string
		start               time.Time
		interval, threshold time.Duration
	}{
		{"zero start", time.Time{}, time.Second, time.Second},
		{"zero interval", start, 0, time.Second},
		{"negative interval", start, -1, time.Second},
		{"zero threshold", start, time.Second, 0},
		{"negative threshold", start, time.Second, -1},
		{"below interval", start, time.Second, time.Second - 1},
		{"above maximum", start, time.Second, MaxSenderFreshnessThreshold + 1},
		{"interval above maximum", start, MaxSenderFreshnessThreshold + 1, MaxSenderFreshnessThreshold},
		{"overflow interval", start, time.Duration(1<<63 - 1), time.Duration(1<<63 - 1)},
		{"overflow threshold", start, time.Second, time.Duration(1<<63 - 1)},
		{"wrapped duration", start, time.Second, time.Duration(-1 << 63)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewSenderFreshnessWithThreshold(tc.start, tc.interval, tc.threshold); err == nil {
				t.Fatal("accepted invalid configuration")
			}
		})
	}
}
