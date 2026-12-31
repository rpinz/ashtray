package publicstatus

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMarkUnknownPersistsAndResetsConfirmations(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(testDir(t), "state")
	cfg := config()
	cfg.EntryConfirmations, cfg.RecoveryConfirmations = 2, 3
	d := mustOpen(t, path, cfg, now)
	for i := 1; i <= 2; i++ {
		observe(t, d, now.Add(time.Duration(i)*time.Second), number(90), nil)
	}
	for i := 3; i <= 4; i++ {
		observe(t, d, now.Add(time.Duration(i)*time.Second), number(0), nil)
	}
	wantStatus(t, d, now.Add(4*time.Second), Critical)
	before := d.state
	if err := d.MarkUnknown(); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, d, now.Add(4*time.Second), Unknown)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cp checkpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		t.Fatal(err)
	}
	if cp.State.Visible || cp.State.Pending != "" || cp.State.Count != 0 ||
		cp.State.Stable != Critical || !cp.State.Last.Equal(before.Last) || !cp.State.LastNow.Equal(before.LastNow) {
		t.Fatalf("unexpected persisted state: %+v", cp.State)
	}
	replay := Sample{Source: cfg.Source, Target: cfg.Target, Sender: cfg.Sender,
		Time: now.Add(4 * time.Second), LossPercent: number(0)}
	if accepted, err := d.Observe(replay, now.Add(5*time.Second)); accepted || err != nil {
		t.Fatal("cursor changed after invalidation", accepted, err)
	}
	for i := 5; i <= 7; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		observe(t, d, at, number(0), nil)
		if i < 7 {
			wantStatus(t, d, at, Unknown)
		}
	}
	wantStatus(t, d, now.Add(7*time.Second), Healthy)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.MarkUnknown(); err == nil {
		t.Fatal("closed detector accepted invalidation")
	}
}

func TestTimeErrorSentinels(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(testDir(t), "state")
	cfg := config()
	cfg.RecoveryConfirmations = 1
	if _, err := testOpen(path, cfg, time.Time{}); !errors.Is(err, ErrInvalidTime) {
		t.Fatalf("zero open time: %v", err)
	}
	d := mustOpen(t, path, cfg, now)
	s := Sample{Source: cfg.Source, Target: cfg.Target, Sender: cfg.Sender,
		Time: now.Add(-time.Second), LossPercent: number(0)}
	if _, err := d.Observe(s, now.Add(-time.Second)); !errors.Is(err, ErrInvalidTime) {
		t.Fatalf("pre-open clock regression: %v", err)
	}
	s.Time = now.Add(time.Second)
	if ok, err := d.Observe(s, now.Add(10*time.Second)); !ok || err != nil {
		t.Fatal(ok, err)
	}
	wantStatus(t, d, now.Add(10*time.Second), Healthy)
	s.Time = now.Add(2 * time.Second)
	if _, err := d.Observe(s, now.Add(9*time.Second)); !errors.Is(err, ErrInvalidTime) {
		t.Fatalf("clock regression: %v", err)
	}
	wantStatus(t, d, now.Add(9*time.Second), Unknown)
	wantStatus(t, d, now.Add(10*time.Second), Healthy)
	if _, err := d.Observe(s, s.Time.Add(cfg.MaxAge)); !errors.Is(err, ErrStale) {
		t.Fatalf("freshness boundary: %v", err)
	}
	s.Time = now.Add(20 * time.Second)
	if _, err := d.Observe(s, now.Add(19*time.Second)); !errors.Is(err, ErrInvalidTime) {
		t.Fatalf("future sample: %v", err)
	}
	s.Time = time.Time{}
	if _, err := d.Observe(s, now.Add(20*time.Second)); !errors.Is(err, ErrInvalidTime) {
		t.Fatalf("zero sample time: %v", err)
	}
	s.Time = now.Add(20 * time.Second)
	if _, err := d.Observe(s, time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)); !errors.Is(err, ErrInvalidTime) {
		t.Fatalf("unrepresentable current time: %v", err)
	}
	wantStatus(t, d, now.Add(20*time.Second), Healthy)
}

func TestMarkUnknownWriteFailurePoisonsDetector(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(testDir(t), "state")
	cfg := config()
	cfg.RecoveryConfirmations = 1
	d := mustOpen(t, path, cfg, now)
	observe(t, d, now.Add(time.Second), number(0), nil)
	wantStatus(t, d, now.Add(time.Second), Healthy)
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	writeErr := d.MarkUnknown()
	if writeErr == nil || errors.Is(writeErr, ErrInvalidTime) || errors.Is(writeErr, ErrStale) {
		t.Fatalf("expected persistence error: %v", writeErr)
	}
	wantStatus(t, d, now.Add(time.Second), Unknown)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	if err := d.MarkUnknown(); !errors.Is(err, writeErr) {
		t.Fatalf("detector not poisoned: %v", err)
	}
	s := Sample{Source: cfg.Source, Target: cfg.Target, Sender: cfg.Sender,
		Time: now.Add(2 * time.Second), LossPercent: number(0)}
	if _, err := d.Observe(s, s.Time); !errors.Is(err, writeErr) {
		t.Fatalf("observation after failure: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d = mustOpen(t, path, cfg, now.Add(2*time.Second))
	wantStatus(t, d, now.Add(2*time.Second), Unknown)
}
