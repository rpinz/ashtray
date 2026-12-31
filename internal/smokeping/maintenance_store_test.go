package smokeping

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const maintenanceTestBinding = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func openTestMaintenanceStore(path string) (*DurableMaintenanceReconciler, error) {
	return OpenDurableMaintenanceReconciler(path, maintenanceTestBinding)
}

func maintenanceStoreTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDurableMaintenanceRestartReconcilesOnlyKnownMismatch(t *testing.T) {
	path := filepath.Join(maintenanceStoreTestDir(t), "checkpoint.json")
	key := MaintenanceDetectorKey{Target: "site/router", Detector: "loss"}
	open := func() *DurableMaintenanceReconciler {
		t.Helper()
		store, err := openTestMaintenanceStore(path)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	store := open()
	if err := store.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	var events []bool
	deliver := func(job MaintenanceNotification) error {
		events = append(events, job.Active)
		return nil
	}
	if offered, err := store.Attempt(key, deliver); err != nil || !offered {
		t.Fatalf("initial raise: %v %v", offered, err)
	}
	if err := store.SetNotificationSuppressed(key, true); err != nil {
		t.Fatal(err)
	}
	if err := store.Observe(key, false); err != nil {
		t.Fatal(err)
	}
	if offered, err := store.Attempt(key, deliver); err != nil || offered {
		t.Fatalf("delivery during suppression: %v %v", offered, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = open()
	if err := store.MarkUnknown(key); err != nil {
		t.Fatal(err)
	}
	if err := store.SetNotificationSuppressed(key, false); err != nil {
		t.Fatal(err)
	}
	if offered, err := store.Attempt(key, deliver); err != nil || offered {
		t.Fatalf("unknown state delivered a clear: %v %v", offered, err)
	}
	if err := store.Observe(key, false); err != nil {
		t.Fatal(err)
	}
	if offered, err := store.Attempt(key, deliver); err != nil || !offered {
		t.Fatalf("fresh recovery: %v %v", offered, err)
	}
	if len(events) != 2 || !events[0] || events[1] {
		t.Fatalf("unexpected transitions: %v", events)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = open()
	defer store.Close()
	if offered, err := store.Attempt(key, deliver); err != nil || offered {
		t.Fatalf("acknowledged event repeated: %v %v", offered, err)
	}
}

func TestDurableMaintenanceUncertainCrashDoesNotOfferStaleJob(t *testing.T) {
	if os.Getenv("ASHTRAY_MAINTENANCE_CRASH_TEST") == "1" {
		store, err := openTestMaintenanceStore(os.Getenv("ASHTRAY_MAINTENANCE_CHECKPOINT"))
		if err != nil {
			os.Exit(80)
		}
		_, _ = store.Attempt(MaintenanceDetectorKey{Target: "site", Detector: "loss"}, func(MaintenanceNotification) error {
			os.Exit(77)
			return nil
		})
		os.Exit(81)
	}
	path := filepath.Join(maintenanceStoreTestDir(t), "checkpoint.json")
	key := MaintenanceDetectorKey{Target: "site", Detector: "loss"}
	store, err := openTestMaintenanceStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestDurableMaintenanceUncertainCrashDoesNotOfferStaleJob$")
	cmd.Env = append(os.Environ(), "ASHTRAY_MAINTENANCE_CRASH_TEST=1", "ASHTRAY_MAINTENANCE_CHECKPOINT="+path)
	if err := cmd.Run(); err == nil {
		t.Fatal("delivery process did not crash")
	} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 77 {
		t.Fatalf("child failed before delivery: %v", err)
	}
	store, err = openTestMaintenanceStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	snapshot, err := store.Snapshot()
	if err != nil || len(snapshot.Detectors) != 1 || !snapshot.Detectors[0].Claimed {
		t.Fatalf("claim was not durable: %+v %v", snapshot, err)
	}
	claim := snapshot.Detectors[0].Pending
	if claim == nil {
		t.Fatal("missing uncertain claim")
	}
	if err := store.SetNotificationSuppressed(key, true); err != nil {
		t.Fatal(err)
	}
	if err := store.Observe(key, false); err != nil {
		t.Fatal(err)
	}
	if err := store.SetNotificationSuppressed(key, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Attempt(key, func(MaintenanceNotification) error { t.Fatal("retried uncertain job"); return nil }); !errors.Is(err, ErrMaintenanceDeliveryUncertain) {
		t.Fatalf("uncertain claim not blocked: %v", err)
	}
	// This assertion represents authoritative external proof, not a timeout.
	if err := store.ResolveClaim(key, claim.ID, true); err != nil {
		t.Fatal(err)
	}
	if offered, err := store.Attempt(key, func(job MaintenanceNotification) error {
		if job.Active {
			t.Fatal("stale raise was retried")
		}
		return nil
	}); err != nil || !offered {
		t.Fatalf("confirmed raise must be reconciled with clear: %v %v", offered, err)
	}
}

func TestDurableMaintenanceLocksAndMissingState(t *testing.T) {
	dir := maintenanceStoreTestDir(t)
	path := filepath.Join(dir, "checkpoint.json")
	store, err := openTestMaintenanceStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openTestMaintenanceStore(path); err == nil {
		t.Fatal("second owner accepted")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenDurableMaintenanceReconciler(path, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"); err == nil {
		t.Fatal("accepted checkpoint for different configuration")
	}
	if _, err := OpenDurableMaintenanceReconciler(path, "not-a-digest"); err == nil {
		t.Fatal("accepted invalid configuration binding")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := openTestMaintenanceStore(path); err == nil {
		t.Fatal("missing existing checkpoint silently reinitialized")
	}
}

func TestDurableMaintenanceUndeliveredRaiseNeverClears(t *testing.T) {
	path := filepath.Join(maintenanceStoreTestDir(t), "state.json")
	key := MaintenanceDetectorKey{Target: "site", Detector: "loss"}
	store, err := openTestMaintenanceStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	if offered, err := store.Attempt(key, func(MaintenanceNotification) error {
		return errors.New("connection failed with unknown outcome")
	}); !offered || !errors.Is(err, ErrMaintenanceDeliveryUncertain) {
		t.Fatalf("delivery failure was not retained: %v %v", offered, err)
	}
	snapshot, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	id := snapshot.Detectors[0].Pending.ID
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = openTestMaintenanceStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Observe(key, false); err != nil {
		t.Fatal(err)
	}
	// Only authoritative external proof, not the failed attempt, permits this.
	if err := store.ResolveClaim(key, id, false); err != nil {
		t.Fatal(err)
	}
	if offered, err := store.Attempt(key, func(MaintenanceNotification) error { t.Fatal("false clear"); return nil }); err != nil || offered {
		t.Fatalf("unnotified incident produced transition: %v %v", offered, err)
	}
}

func TestDurableMaintenanceWindowBoundaries(t *testing.T) {
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	plan, err := NewMaintenancePlan(MaintenanceConfig{Enabled: true, Windows: []MaintenanceWindow{{
		ID: "upgrade", Start: start, End: end, Targets: []string{"site"},
		Action: MaintenanceSuppressNotifications,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	store, err := openTestMaintenanceStore(filepath.Join(maintenanceStoreTestDir(t), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	key := MaintenanceDetectorKey{Target: "site", Detector: "loss"}
	setTime := func(at time.Time) {
		t.Helper()
		if err := store.SetNotificationSuppressed(key, plan.DecisionAt(key.Target, key.Sender, at).SuppressNotifications); err != nil {
			t.Fatal(err)
		}
	}
	setTime(start.Add(-time.Nanosecond))
	if err := store.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	if offered, err := store.Attempt(key, func(job MaintenanceNotification) error {
		if !job.Active {
			t.Fatal("expected initial raise")
		}
		return nil
	}); err != nil || !offered {
		t.Fatalf("pre-window raise: %v %v", offered, err)
	}
	setTime(start)
	if err := store.Observe(key, false); err != nil {
		t.Fatal(err)
	}
	if offered, err := store.Attempt(key, func(MaintenanceNotification) error { t.Fatal("suppressed delivery"); return nil }); err != nil || offered {
		t.Fatalf("start boundary: %v %v", offered, err)
	}
	setTime(end)
	if offered, err := store.Attempt(key, func(job MaintenanceNotification) error {
		if job.Active {
			t.Fatal("expected clear")
		}
		return nil
	}); err != nil || !offered {
		t.Fatalf("end boundary: %v %v", offered, err)
	}
}

func TestDurableMaintenanceRejectsUnsafeState(t *testing.T) {
	dir := maintenanceStoreTestDir(t)
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.json")
	if _, err := openTestMaintenanceStore(path); err == nil {
		t.Fatal("accepted non-private directory")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "other")
	if err := os.WriteFile(target, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := openTestMaintenanceStore(path); err == nil {
		t.Fatal("accepted symlink checkpoint")
	}
}

func TestDurableMaintenanceRejectsUnsafeAncestors(t *testing.T) {
	root := maintenanceStoreTestDir(t)
	parent := filepath.Join(root, "parent")
	dir := filepath.Join(parent, "private")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(parent, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	if _, err := openTestMaintenanceStore(filepath.Join(root, "alias", "private", "state.json")); err == nil {
		t.Fatal("accepted symlink ancestor")
	}
	if err := os.Chmod(parent, 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := openTestMaintenanceStore(filepath.Join(dir, "state.json")); err == nil {
		t.Fatal("accepted writable ancestor without sticky protection")
	}
}

func TestDurableMaintenanceSerializesDeliveryAndDetectorChanges(t *testing.T) {
	store, err := openTestMaintenanceStore(filepath.Join(maintenanceStoreTestDir(t), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	key := MaintenanceDetectorKey{Target: "site", Detector: "loss"}
	if err := store.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	entered, finish := make(chan struct{}), make(chan struct{})
	attemptDone := make(chan error, 1)
	go func() {
		_, err := store.Attempt(key, func(MaintenanceNotification) error {
			close(entered)
			<-finish
			return nil
		})
		attemptDone <- err
	}()
	<-entered
	var wg sync.WaitGroup
	wg.Add(1)
	updateDone := make(chan error, 1)
	go func() {
		defer wg.Done()
		updateDone <- store.Observe(key, false)
	}()
	select {
	case err := <-updateDone:
		t.Fatalf("detector changed during in-flight delivery: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	close(finish)
	if err := <-attemptDone; err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if err := <-updateDone; err != nil {
		t.Fatal(err)
	}
	if offered, err := store.Attempt(key, func(job MaintenanceNotification) error {
		if job.Active {
			t.Fatal("expected clear")
		}
		return nil
	}); err != nil || !offered {
		t.Fatalf("missing reconciled clear: %v %v", offered, err)
	}
}

func TestDurableMaintenancePoisonsAfterPersistenceFailure(t *testing.T) {
	store, err := openTestMaintenanceStore(filepath.Join(maintenanceStoreTestDir(t), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	key := MaintenanceDetectorKey{Target: "site", Detector: "loss"}
	if err := store.Observe(key, true); err != nil {
		t.Fatal(err)
	}
	_ = store.dir.Close()
	called := false
	if _, err := store.Attempt(key, func(MaintenanceNotification) error { called = true; return nil }); err == nil || called {
		t.Fatalf("delivery after failed checkpoint: called=%v err=%v", called, err)
	}
	if err := store.Observe(key, false); err == nil {
		t.Fatal("store accepted mutation after uncertain persistence")
	}
	_ = store.Close()
}
