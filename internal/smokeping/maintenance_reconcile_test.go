package smokeping

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
)

func TestMaintenanceReconcilerEmitsOneActualMismatchOnWindowExit(t *testing.T) {
	reconciler := NewMaintenanceReconciler()
	key := MaintenanceDetectorKey{Target: "site-a", Sender: "edge-1", Detector: "loss"}
	if err := reconciler.SetNotificationSuppressed(key, true); err != nil {
		t.Fatal(err)
	}
	if err := reconciler.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := reconciler.Claim(key); ok {
		t.Fatal("notification escaped suppression")
	}
	if err := reconciler.SetNotificationSuppressed(key, false); err != nil {
		t.Fatal(err)
	}
	raised, ok := reconciler.Claim(key)
	if !ok || !raised.Active || raised.State != "raised" {
		t.Fatalf("exit should queue one raise for the active detector: %#v, %v", raised, ok)
	}
	if err := reconciler.SetNotificationSuppressed(key, false); err != nil {
		t.Fatal(err)
	}
	again, ok := reconciler.Claim(key)
	if !ok || again.ID != raised.ID {
		t.Fatalf("repeated exit created another transition: %#v, %v", again, ok)
	}
	if err := reconciler.Acknowledge(key, raised.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := reconciler.Claim(key); ok {
		t.Fatal("acknowledged raise was emitted again")
	}

	if err := reconciler.SetNotificationSuppressed(key, true); err != nil {
		t.Fatal(err)
	}
	if err := reconciler.Observe(key, false); err != nil {
		t.Fatal(err)
	}
	if err := reconciler.SetNotificationSuppressed(key, false); err != nil {
		t.Fatal(err)
	}
	cleared, ok := reconciler.Claim(key)
	if !ok || cleared.Active || cleared.State != "cleared" {
		t.Fatalf("exit should queue one clear for the actual inactive detector: %#v, %v", cleared, ok)
	}
	if err := reconciler.Acknowledge(key, cleared.ID); err != nil {
		t.Fatal(err)
	}
}

func TestMaintenanceReconcilerNeverClearsUnknownOrUnnotifiedState(t *testing.T) {
	reconciler := NewMaintenanceReconciler()
	key := MaintenanceDetectorKey{Target: "site-a", Detector: "loss"}

	if err := reconciler.SetNotificationSuppressed(key, true); err != nil {
		t.Fatal(err)
	}
	if err := reconciler.Observe(key, false); err != nil {
		t.Fatal(err)
	}
	if err := reconciler.SetNotificationSuppressed(key, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := reconciler.Claim(key); ok {
		t.Fatal("inactive but never-notified state must not generate a clear")
	}

	if err := reconciler.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	raised, ok := reconciler.Claim(key)
	if !ok || !raised.Active {
		t.Fatalf("active mismatch should queue a raise: %#v, %v", raised, ok)
	}
	if err := reconciler.Acknowledge(key, raised.ID); err != nil {
		t.Fatal(err)
	}
	if err := reconciler.SetNotificationSuppressed(key, true); err != nil {
		t.Fatal(err)
	}
	if err := reconciler.MarkUnknown(key); err != nil {
		t.Fatal(err)
	}
	if err := reconciler.SetNotificationSuppressed(key, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := reconciler.Claim(key); ok {
		t.Fatal("unknown state must not clear a previously raised incident")
	}
}

func TestMaintenanceReconcilerPauseKeepsDetectorUnknownUntilFreshResult(t *testing.T) {
	reconciler := NewMaintenanceReconciler()
	key := MaintenanceDetectorKey{Target: "site-a", Detector: "loss"}
	if err := reconciler.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	raised, ok := reconciler.Claim(key)
	if !ok || !raised.Active {
		t.Fatalf("expected initial raise: %#v, %v", raised, ok)
	}
	if err := reconciler.Acknowledge(key, raised.ID); err != nil {
		t.Fatal(err)
	}

	if err := reconciler.SetMeasurementsPaused(key, true); err != nil {
		t.Fatal(err)
	}
	if err := reconciler.Observe(key, false); !errors.Is(err, ErrMaintenanceMeasurementsPaused) {
		t.Fatalf("paused detector accepted synthetic result: %v", err)
	}
	snapshot := reconciler.Snapshot()
	if len(snapshot.Detectors) != 1 || snapshot.Detectors[0].DetectorKnown {
		t.Fatalf("pause must leave the detector unknown: %#v", snapshot)
	}
	restored, err := RestoreMaintenanceReconciler(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.Observe(key, false); !errors.Is(err, ErrMaintenanceMeasurementsPaused) {
		t.Fatalf("restored paused state accepted a measurement: %v", err)
	}
	if err := restored.SetMeasurementsPaused(key, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := restored.Claim(key); ok {
		t.Fatal("restart or pause exit inferred a recovery from unknown state")
	}
	if err := restored.Observe(key, false); err != nil {
		t.Fatal(err)
	}
	cleared, ok := restored.Claim(key)
	if !ok || cleared.Active || cleared.State != "cleared" {
		t.Fatalf("fresh actual inactive result should clear the notified incident: %#v, %v", cleared, ok)
	}
}

func TestMaintenanceReconcilerCheckpointRestoresPendingOutbox(t *testing.T) {
	reconciler := NewMaintenanceReconciler()
	key := MaintenanceDetectorKey{Target: "site-a", Sender: "edge-1", Detector: "latency"}
	if err := reconciler.SetNotificationSuppressed(key, true); err != nil {
		t.Fatal(err)
	}
	if err := reconciler.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	if err := reconciler.SetNotificationSuppressed(key, false); err != nil {
		t.Fatal(err)
	}
	pending, ok := reconciler.Claim(key)
	if !ok {
		t.Fatal("expected pending raise")
	}
	encoded, err := json.Marshal(reconciler.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var snapshot MaintenanceReconcilerSnapshot
	if err := json.Unmarshal(encoded, &snapshot); err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreMaintenanceReconciler(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	restoredPending, ok := restored.Claim(key)
	if !ok || restoredPending.ID != pending.ID || restoredPending.State != pending.State {
		t.Fatalf("pending transition changed across restore: %#v, %v", restoredPending, ok)
	}
	if err := restored.Acknowledge(key, restoredPending.ID); err != nil {
		t.Fatal(err)
	}
	if err := restored.Observe(key, false); err != nil {
		t.Fatal(err)
	}
	if cleared, ok := restored.Claim(key); !ok || cleared.State != "cleared" {
		t.Fatalf("restored notified state did not reconcile: %#v, %v", cleared, ok)
	}
}

func TestRestoreMaintenanceReconcilerRejectsInvalidSnapshot(t *testing.T) {
	invalid := MaintenanceReconcilerSnapshot{
		Version: 1, NextSequence: 2,
		Detectors: []MaintenanceDetectorSnapshot{{
			Key:    MaintenanceDetectorKey{Target: "site-a", Detector: "loss"},
			Paused: true, DetectorKnown: true,
		}},
	}
	if _, err := RestoreMaintenanceReconciler(invalid); err == nil {
		t.Fatal("accepted paused detector with known state")
	}
}

func TestMaintenanceReconcilerHasBoundedDetectorState(t *testing.T) {
	reconciler := NewMaintenanceReconciler()
	for i := 0; i < maxMaintenanceDetectorStates; i++ {
		key := MaintenanceDetectorKey{Target: "site", Detector: fmt.Sprintf("detector-%d", i)}
		if err := reconciler.MarkUnknown(key); err != nil {
			t.Fatalf("insert detector %d: %v", i, err)
		}
	}
	if err := reconciler.MarkUnknown(MaintenanceDetectorKey{Target: "site", Detector: "overflow"}); !errors.Is(err, errMaintenanceReconcilerFull) {
		t.Fatalf("expected bounded-state error, got %v", err)
	}
}

func TestMaintenanceReconcilerCancelsUnclaimedStaleTransitions(t *testing.T) {
	key := MaintenanceDetectorKey{Target: "site", Detector: "loss"}
	r := NewMaintenanceReconciler()
	if err := r.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	if err := r.Observe(key, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Claim(key); ok {
		t.Fatal("unclaimed raise survived recovery")
	}
	if err := r.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	raise, ok := r.Claim(key)
	if !ok {
		t.Fatal("missing raise")
	}
	if err := r.Acknowledge(key, raise.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.Observe(key, false); err != nil {
		t.Fatal(err)
	}
	if err := r.SetNotificationSuppressed(key, true); err != nil {
		t.Fatal(err)
	}
	if err := r.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	if err := r.SetNotificationSuppressed(key, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Claim(key); ok {
		t.Fatal("unclaimed clear survived renewed incident")
	}
}

func TestMaintenanceReconcilerUnknownNeverOffersUnclaimedOrClaimedClear(t *testing.T) {
	for _, claimed := range []bool{false, true} {
		t.Run(fmt.Sprintf("claimed=%t", claimed), func(t *testing.T) {
			key := MaintenanceDetectorKey{Target: "site", Detector: "loss"}
			r := NewMaintenanceReconciler()
			if err := r.Observe(key, true); err != nil {
				t.Fatal(err)
			}
			raise, _ := r.Claim(key)
			if err := r.Acknowledge(key, raise.ID); err != nil {
				t.Fatal(err)
			}
			if err := r.Observe(key, false); err != nil {
				t.Fatal(err)
			}
			var clear MaintenanceNotification
			if claimed {
				clear, _ = r.Claim(key)
			}
			if err := r.MarkUnknown(key); err != nil {
				t.Fatal(err)
			}
			restored, err := RestoreMaintenanceReconciler(r.Snapshot())
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := restored.Claim(key); ok {
				t.Fatal("unknown detector offered a clear")
			}
			unresolved, exists := restored.UnresolvedClaim(key)
			if exists != claimed || (claimed && unresolved.ID != clear.ID) {
				t.Fatalf("incorrect unresolved claim: %#v exists=%v", unresolved, exists)
			}
			if err := restored.Observe(key, false); err != nil {
				t.Fatal(err)
			}
			offered, ok := restored.Claim(key)
			if !ok || offered.Active || (claimed && offered.ID != clear.ID) {
				t.Fatalf("fresh recovery should offer valid clear: %#v %v", offered, ok)
			}
		})
	}
}

func TestMaintenanceReconcilerBlocksUncertainStaleDeliveryUntilResolved(t *testing.T) {
	for _, delivered := range []bool{false, true} {
		t.Run(fmt.Sprintf("delivered=%t", delivered), func(t *testing.T) {
			key := MaintenanceDetectorKey{Target: "site", Detector: "loss"}
			r := NewMaintenanceReconciler()
			if err := r.Observe(key, true); err != nil {
				t.Fatal(err)
			}
			raise, _ := r.Claim(key)
			if err := r.Acknowledge(key, raise.ID); err != nil {
				t.Fatal(err)
			}
			if err := r.Observe(key, false); err != nil {
				t.Fatal(err)
			}
			clear, ok := r.Claim(key)
			if !ok || clear.Active {
				t.Fatal("missing initial clear")
			}
			// The attempted clear may have reached downstream before a crash.
			if err := r.Observe(key, true); err != nil {
				t.Fatal(err)
			}
			restored, err := RestoreMaintenanceReconciler(r.Snapshot())
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := restored.Claim(key); ok {
				t.Fatal("stale clear was offered for delivery")
			}
			if pending, ok := restored.UnresolvedClaim(key); !ok || pending.ID != clear.ID {
				t.Fatal("uncertain delivery was discarded")
			}
			if err := restored.ResolveClaim(key, clear.ID, delivered); err != nil {
				t.Fatal(err)
			}
			next, ok := restored.Claim(key)
			if delivered {
				if !ok || !next.Active || next.ID == raise.ID || next.ID == clear.ID {
					t.Fatalf("confirmed clear needs compensating raise: %#v %v", next, ok)
				}
			} else if ok {
				t.Fatalf("proven-undelivered clear needs no raise: %#v", next)
			}
		})
	}
}

func TestMaintenanceReconcilerBlocksStaleClaimedRaise(t *testing.T) {
	key := MaintenanceDetectorKey{Target: "site", Detector: "loss"}
	r := NewMaintenanceReconciler()
	if err := r.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	raise, _ := r.Claim(key)
	if err := r.Observe(key, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Claim(key); ok {
		t.Fatal("stale raise was offered for retry")
	}
	if err := r.Acknowledge(key, raise.ID); err != nil {
		t.Fatal(err)
	}
	clear, ok := r.Claim(key)
	if !ok || clear.Active {
		t.Fatalf("confirmed delivered raise requires clear: %#v %v", clear, ok)
	}
}

func TestMaintenanceReconcilerPauseKeepsClaimUnresolved(t *testing.T) {
	key := MaintenanceDetectorKey{Target: "site", Detector: "loss"}
	r := NewMaintenanceReconciler()
	if err := r.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	raise, _ := r.Claim(key)
	if err := r.Acknowledge(key, raise.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.Observe(key, false); err != nil {
		t.Fatal(err)
	}
	clear, ok := r.Claim(key)
	if !ok {
		t.Fatal("missing clear")
	}
	if err := r.SetMeasurementsPaused(key, true); err != nil {
		t.Fatal(err)
	}
	if err := r.SetMeasurementsPaused(key, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Claim(key); ok {
		t.Fatal("unpause offered clear without a fresh measurement")
	}
	if claim, ok := r.UnresolvedClaim(key); !ok || claim.ID != clear.ID {
		t.Fatal("unpause lost a potentially delivered claim")
	}
	if err := r.ResolveClaim(key, clear.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Claim(key); ok {
		t.Fatal("resolving undelivered clear treated unknown as recovery")
	}
}

func TestMaintenanceReconcilerRejectsInvalidClaimResolution(t *testing.T) {
	key := MaintenanceDetectorKey{Target: "site", Detector: "loss"}
	r := NewMaintenanceReconciler()
	if err := r.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	snapshot := r.Snapshot()
	id := snapshot.Detectors[0].Pending.ID
	if err := r.Acknowledge(key, id); err == nil {
		t.Fatal("acknowledged an unclaimed job")
	}
	if err := r.ResolveClaim(key, id, false); err == nil {
		t.Fatal("resolved an unclaimed job")
	}
	notification, ok := r.Claim(key)
	if !ok || notification.ID != id {
		t.Fatal("invalid resolution mutated pending job")
	}
	if err := r.ResolveClaim(key, "wrong-id", false); err == nil {
		t.Fatal("resolved wrong claim")
	}
	if err := r.Acknowledge(key, id); err != nil {
		t.Fatal(err)
	}
	if err := r.Acknowledge(key, id); err == nil {
		t.Fatal("acknowledged a completed claim twice")
	}
}

func TestMaintenanceReconcilerRejectsCorruptCurrentSnapshot(t *testing.T) {
	key := MaintenanceDetectorKey{Target: "site", Detector: "loss"}
	r := NewMaintenanceReconciler()
	if err := r.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	stale := r.Snapshot()
	stale.Detectors[0].DetectorActive = false
	if _, err := RestoreMaintenanceReconciler(stale); err == nil {
		t.Fatal("accepted stale unclaimed transition")
	}
	missing := r.Snapshot()
	missing.Detectors[0].Pending = nil
	missing.Detectors[0].Claimed = true
	if _, err := RestoreMaintenanceReconciler(missing); err == nil {
		t.Fatal("accepted a claim without a notification")
	}
}

func TestMaintenanceReconcilerRestoresLegacyPendingAsClaimed(t *testing.T) {
	key := MaintenanceDetectorKey{Target: "site", Detector: "loss"}
	r := NewMaintenanceReconciler()
	if err := r.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	snapshot := r.Snapshot()
	snapshot.Version = 1
	restored, err := RestoreMaintenanceReconciler(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	claim, ok := restored.UnresolvedClaim(key)
	if !ok {
		t.Fatal("legacy pending job may have been delivered")
	}
	if err := restored.MarkUnknown(key); err != nil {
		t.Fatal(err)
	}
	if _, ok := restored.Claim(key); ok {
		t.Fatal("unknown detector offered legacy job")
	}
	if err := restored.ResolveClaim(key, claim.ID, true); err != nil {
		t.Fatal(err)
	}
}

func TestMaintenanceReconcilerConcurrentOperations(t *testing.T) {
	r := NewMaintenanceReconciler()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := MaintenanceDetectorKey{Target: "site", Detector: fmt.Sprintf("detector-%d", i)}
			for j := 0; j < 100; j++ {
				if err := r.Observe(key, j%2 == 0); err != nil {
					t.Error(err)
				}
				if err := r.MarkUnknown(key); err != nil {
					t.Error(err)
				}
				_ = r.Snapshot()
			}
		}(i)
	}
	wg.Wait()
	if _, err := RestoreMaintenanceReconciler(r.Snapshot()); err != nil {
		t.Fatal(err)
	}
}
