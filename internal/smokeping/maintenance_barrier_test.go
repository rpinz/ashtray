package smokeping

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func receiverBarrierFixture(t *testing.T) (string, ReceiverMaintenanceBarrierConfig) {
	t.Helper()
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "barrier.json"), ReceiverMaintenanceBarrierConfig{
		Sender: "agent1", Target: "site/router", Window: "upgrade",
		Start: start, End: start.Add(time.Hour), Generation: 7,
	}
}

func TestReceiverMaintenanceBarrierRestartReplayAndExpiry(t *testing.T) {
	path, cfg := receiverBarrierFixture(t)
	b, err := OpenReceiverMaintenanceBarrier(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	known, active, resetCount := true, true, 0
	applyClear := func() error { known, active = true, false; return nil }
	reset := func(received ReceiverMaintenanceBarrierConfig) error {
		if received != cfg {
			t.Fatal("reset received an unexpected generation or identity")
		}
		resetCount++
		known, active = false, false
		return nil
	}
	if err := b.ApplySample(cfg.Start.Add(-time.Second), 6, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := b.ApplySample(cfg.Start, 6, applyClear); err == nil || !known || !active {
		t.Fatal("sample crossed the window before a durable reset")
	}
	if err := b.Begin(cfg.Start, reset); err != nil {
		t.Fatal(err)
	}
	if known || resetCount != 1 {
		t.Fatal("begin did not invalidate detector state")
	}
	if err := b.Acknowledge(cfg.Start, 6); err == nil {
		t.Fatal("accepted wrong sender generation")
	}
	if err := b.Acknowledge(cfg.Start, 7); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	b, err = OpenReceiverMaintenanceBarrier(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplySample(cfg.End.Add(-time.Nanosecond), 7, applyClear); err == nil ||
		b.ApplySample(cfg.End, 6, applyClear) == nil || known {
		t.Fatal("paused or replayed sample caused recovery")
	}
	if err := b.Begin(cfg.End, reset); err == nil || resetCount != 1 {
		t.Fatal("expired window unexpectedly issued another acknowledgement")
	}
	if err := b.ApplySample(cfg.End, 7, applyClear); err == nil || known {
		t.Fatal("sample crossed the window before the closing gap marker")
	}
	if err := b.Resume(cfg.End, func(ReceiverMaintenanceBarrierConfig) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := b.ApplySample(cfg.End, 7, applyClear); err != nil || !known || active {
		t.Fatal("acknowledged post-window real sample did not apply")
	}
}

func TestReceiverMaintenanceBarrierResumeFailureSurvivesRestart(t *testing.T) {
	path, cfg := receiverBarrierFixture(t)
	b, err := OpenReceiverMaintenanceBarrier(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Begin(cfg.Start, func(ReceiverMaintenanceBarrierConfig) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := b.Acknowledge(cfg.Start, cfg.Generation); err != nil {
		t.Fatal(err)
	}
	failed := errors.New("injected marker failure")
	if err := b.Resume(cfg.End, func(ReceiverMaintenanceBarrierConfig) error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("marker failure was hidden: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	b, err = OpenReceiverMaintenanceBarrier(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.ApplySample(cfg.End, cfg.Generation, func() error { t.Fatal("sample applied while resuming"); return nil }); err == nil {
		t.Fatal("accepted sample without closing marker")
	}
	markers := 0
	if err := b.Resume(cfg.End, func(ReceiverMaintenanceBarrierConfig) error { markers++; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := b.Resume(cfg.End, func(ReceiverMaintenanceBarrierConfig) error { markers++; return nil }); err != nil || markers != 1 {
		t.Fatalf("closing marker was repeated: %d, %v", markers, err)
	}
	if err := b.ApplySample(cfg.End, cfg.Generation, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestReceiverMaintenanceBarrierPendingRecoveryFailsClosed(t *testing.T) {
	path, cfg := receiverBarrierFixture(t)
	b, err := OpenReceiverMaintenanceBarrier(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	failed := errors.New("injected durable reset failure")
	if err := b.Begin(cfg.Start, func(ReceiverMaintenanceBarrierConfig) error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("reset failure was hidden: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	b, err = OpenReceiverMaintenanceBarrier(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.Acknowledge(cfg.Start, cfg.Generation); err == nil {
		t.Fatal("pending barrier accepted sender acknowledgement")
	}
	if err := b.ApplySample(cfg.End, cfg.Generation, func() error { t.Fatal("pending sample applied"); return nil }); err == nil {
		t.Fatal("pending barrier accepted a sample")
	}
	resets := 0
	err = b.Begin(cfg.End, func(ReceiverMaintenanceBarrierConfig) error { resets++; return nil })
	if err == nil || resets != 1 {
		t.Fatal("expired pending reset was not applied or was acknowledged")
	}
	if err := b.Acknowledge(cfg.End, cfg.Generation); err == nil {
		t.Fatal("expired barrier accepted an acknowledgement")
	}
	if err := b.ApplySample(cfg.End, cfg.Generation, func() error { return nil }); err == nil {
		t.Fatal("unacknowledged barrier accepted a post-window sample")
	}
}

func TestReceiverMaintenanceBarrierOwnershipAndBinding(t *testing.T) {
	path, cfg := receiverBarrierFixture(t)
	b, err := OpenReceiverMaintenanceBarrier(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenReceiverMaintenanceBarrier(path, cfg); err == nil {
		t.Fatal("accepted another checkpoint owner")
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	changed := cfg
	changed.Generation++
	if _, err := OpenReceiverMaintenanceBarrier(path, changed); err == nil {
		t.Fatal("accepted a changed generation")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenReceiverMaintenanceBarrier(path, cfg); err == nil {
		t.Fatal("recreated a missing checkpoint with existing lock")
	}
}

func TestReceiverMaintenanceBarrierSerializesResetWithSamples(t *testing.T) {
	path, cfg := receiverBarrierFixture(t)
	b, err := OpenReceiverMaintenanceBarrier(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	entered, release, beginDone := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		beginDone <- b.Begin(cfg.Start, func(ReceiverMaintenanceBarrierConfig) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	var applied atomic.Bool
	sampleDone := make(chan error, 1)
	go func() {
		sampleDone <- b.ApplySample(cfg.End, cfg.Generation, func() error { applied.Store(true); return nil })
	}()
	close(release)
	if err := <-beginDone; err != nil {
		t.Fatal(err)
	}
	if err := <-sampleDone; err == nil || applied.Load() {
		t.Fatal("sample escaped an unacknowledged barrier")
	}
}
