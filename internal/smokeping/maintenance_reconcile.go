package smokeping

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
)

const (
	maintenanceReconcilerSnapshotVersion = 2
	maxMaintenanceDetectorStates         = 4096
	maxMaintenanceTargetID               = 256
	maxMaintenanceSenderID               = 256
	maxMaintenanceDetectorID             = 128
)

var (
	// ErrMaintenanceMeasurementsPaused indicates that no detector observation
	// may be accepted until the pause has ended.
	ErrMaintenanceMeasurementsPaused = errors.New("maintenance measurements are paused")
	errMaintenanceReconcilerFull     = errors.New("maintenance reconciler state limit reached")
)

// MaintenanceDetectorKey uniquely identifies one detector's state.
type MaintenanceDetectorKey struct {
	Target   string `json:"target"`
	Sender   string `json:"sender,omitempty"`
	Detector string `json:"detector"`
}

// MaintenanceNotification is a durable-outbox transition request. Active=true
// is a raise; Active=false is a clear. ID remains stable across snapshot restore.
type MaintenanceNotification struct {
	ID       string                 `json:"id"`
	Sequence uint64                 `json:"sequence"`
	Key      MaintenanceDetectorKey `json:"key"`
	Active   bool                   `json:"active"`
	State    string                 `json:"state"`
}

type maintenanceDetectorState struct {
	detectorKnown  bool
	detectorActive bool
	notifiedKnown  bool
	notifiedActive bool
	suppressed     bool
	paused         bool
	pending        *MaintenanceNotification
	claimed        bool
}

// MaintenanceDetectorSnapshot is the persisted state of one detector.
type MaintenanceDetectorSnapshot struct {
	Key            MaintenanceDetectorKey   `json:"key"`
	DetectorKnown  bool                     `json:"detector_known"`
	DetectorActive bool                     `json:"detector_active"`
	NotifiedKnown  bool                     `json:"notified_known"`
	NotifiedActive bool                     `json:"notified_active"`
	Suppressed     bool                     `json:"suppressed"`
	Paused         bool                     `json:"paused"`
	Pending        *MaintenanceNotification `json:"pending,omitempty"`
	Claimed        bool                     `json:"claimed,omitempty"`
}

// MaintenanceReconcilerSnapshot is a versioned checkpoint. A claimed job is
// potentially delivered, even after a crash. Never discard such a job based
// only on a detector change: resolve its delivery outcome first.
type MaintenanceReconcilerSnapshot struct {
	Version      int                           `json:"version"`
	NextSequence uint64                        `json:"next_sequence"`
	Detectors    []MaintenanceDetectorSnapshot `json:"detectors"`
}

// MaintenanceReconciler keeps current detector state independent from the last
// notified state, with at most one pending transition per detector. Its methods
// are concurrency-safe, but that does not make the caller's persistence and
// delivery transaction atomic. See Claim for the required ownership protocol.
type MaintenanceReconciler struct {
	mu           sync.Mutex
	nextSequence uint64
	detectors    map[MaintenanceDetectorKey]*maintenanceDetectorState
}

// NewMaintenanceReconciler returns an empty in-memory reconciler. Use
// RestoreMaintenanceReconciler to continue a persisted instance after restart;
// starting over resets notification IDs and loses any unresolved delivery.
func NewMaintenanceReconciler() *MaintenanceReconciler {
	return &MaintenanceReconciler{
		nextSequence: 1,
		detectors:    make(map[MaintenanceDetectorKey]*maintenanceDetectorState),
	}
}

// RestoreMaintenanceReconciler validates and restores a checkpoint. Version 1
// pending jobs are conservatively considered claimed, since the old snapshot
// cannot establish whether they were offered. The caller must restore before
// processing observations or delivery and follow the Claim ownership protocol.
func RestoreMaintenanceReconciler(snapshot MaintenanceReconcilerSnapshot) (*MaintenanceReconciler, error) {
	if (snapshot.Version != 1 && snapshot.Version != maintenanceReconcilerSnapshotVersion) || snapshot.NextSequence == 0 ||
		len(snapshot.Detectors) > maxMaintenanceDetectorStates {
		return nil, errors.New("invalid maintenance reconciler snapshot header")
	}
	reconciler := NewMaintenanceReconciler()
	reconciler.nextSequence = snapshot.NextSequence
	pendingSequences := make(map[uint64]struct{}, len(snapshot.Detectors))
	for _, entry := range snapshot.Detectors {
		if !validMaintenanceDetectorKey(entry.Key) || entry.DetectorActive && !entry.DetectorKnown ||
			entry.NotifiedActive && !entry.NotifiedKnown || entry.Paused && entry.DetectorKnown {
			return nil, errors.New("invalid maintenance detector snapshot")
		}
		if _, exists := reconciler.detectors[entry.Key]; exists {
			return nil, errors.New("duplicate maintenance detector snapshot")
		}
		if entry.Pending == nil && entry.Claimed {
			return nil, errors.New("claimed maintenance notification is missing")
		}
		state := &maintenanceDetectorState{
			detectorKnown: entry.DetectorKnown, detectorActive: entry.DetectorActive,
			notifiedKnown: entry.NotifiedKnown, notifiedActive: entry.NotifiedActive,
			suppressed: entry.Suppressed, paused: entry.Paused,
		}
		if entry.Pending != nil {
			pending := *entry.Pending
			if pending.Key != entry.Key || pending.Sequence == 0 || pending.Sequence >= snapshot.NextSequence ||
				pending.ID != maintenanceNotificationID(entry.Key, pending.Sequence) ||
				pending.State != maintenanceNotificationState(pending.Active) {
				return nil, errors.New("invalid pending maintenance notification")
			}
			if _, exists := pendingSequences[pending.Sequence]; exists {
				return nil, errors.New("duplicate maintenance notification sequence")
			}
			pendingSequences[pending.Sequence] = struct{}{}
			state.pending = &pending
			state.claimed = entry.Claimed || snapshot.Version == 1
			if !state.claimed && !maintenancePendingMatches(state) {
				return nil, errors.New("stale unclaimed maintenance notification")
			}
		}
		reconciler.detectors[entry.Key] = state
	}
	return reconciler, nil
}

// Observe accepts an actual detector result. It never accepts a synthetic
// result during a measurement pause. While notifications are suppressed, the
// detector state advances but the notification state does not.
func (r *MaintenanceReconciler) Observe(key MaintenanceDetectorKey, active bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	state, err := r.stateLocked(key)
	if err != nil {
		return err
	}
	if state.paused {
		return ErrMaintenanceMeasurementsPaused
	}
	next := *state
	next.detectorKnown, next.detectorActive = true, active
	if err := r.reconcileLocked(key, &next); err != nil {
		return err
	}
	*state = next
	return nil
}

// MarkUnknown records that no trustworthy detector result is currently
// available. Unknown is not treated as inactive and cannot generate a clear.
func (r *MaintenanceReconciler) MarkUnknown(key MaintenanceDetectorKey) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	state, err := r.stateLocked(key)
	if err != nil {
		return err
	}
	state.detectorKnown, state.detectorActive = false, false
	r.discardStaleUnclaimedLocked(state)
	return nil
}

// SetNotificationSuppressed changes whether pending notifications may be
// offered. On exit it queues at most one transition for the actual-vs-notified
// mismatch; it does not synthesize detector state.
func (r *MaintenanceReconciler) SetNotificationSuppressed(key MaintenanceDetectorKey, suppressed bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	state, err := r.stateLocked(key)
	if err != nil {
		return err
	}
	next := *state
	next.suppressed = suppressed
	if err := r.reconcileLocked(key, &next); err != nil {
		return err
	}
	*state = next
	return nil
}

// SetMeasurementsPaused freezes detector state as unknown while paused. Ending
// the pause leaves it unknown until Observe receives a real fresh result.
func (r *MaintenanceReconciler) SetMeasurementsPaused(key MaintenanceDetectorKey, paused bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	state, err := r.stateLocked(key)
	if err != nil {
		return err
	}
	state.paused = paused
	if paused {
		state.detectorKnown, state.detectorActive = false, false
		r.discardStaleUnclaimedLocked(state)
	}
	return nil
}

// Claim marks a currently valid transition as potentially delivered and returns
// it. An unknown detector never offers a transition, including a retry of an
// already claimed clear. Stale unclaimed jobs are discarded; claimed jobs are
// retained even if stale or unknown, and cannot be retried until they match
// current known state or their outcome is resolved with ResolveClaim.
//
// The caller must provide one owner for each checkpoint and a single delivery
// worker per detector, with at most one attempt in flight. Serialize every
// reconciler mutation and its atomic durable Snapshot with all other mutations
// and snapshots. Persist the claimed snapshot BEFORE starting any side effect;
// after delivery, Acknowledge and persist before processing more work. A crash
// or uncertain delivery leaves the claim unresolved. Retry the same ID only
// when Claim offers it again, and use downstream ID deduplication. No method
// can cancel or retract a delivery already in flight; serialize a delivery
// attempt with suppression, pause, and detector updates for that detector.
// If persistence fails, stop and restore the last durable snapshot before
// attempting further work. Never start multiple owners from the same snapshot.
func (r *MaintenanceReconciler) Claim(key MaintenanceDetectorKey) (MaintenanceNotification, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.detectors[key]
	if state == nil || state.pending == nil || state.suppressed || state.paused || !maintenancePendingMatches(state) {
		return MaintenanceNotification{}, false
	}
	state.claimed = true
	return *state.pending, true
}

// UnresolvedClaim returns a potentially delivered job for outcome lookup only;
// it is not permission to deliver or retry it. See Claim and ResolveClaim.
func (r *MaintenanceReconciler) UnresolvedClaim(key MaintenanceDetectorKey) (MaintenanceNotification, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.detectors[key]
	if state == nil || state.pending == nil || !state.claimed {
		return MaintenanceNotification{}, false
	}
	return *state.pending, true
}

// Acknowledge records a confirmed successful delivery, including when its
// detector has since changed. Persist its snapshot before subsequent work.
func (r *MaintenanceReconciler) Acknowledge(key MaintenanceDetectorKey, id string) error {
	return r.ResolveClaim(key, id, true)
}

// ResolveClaim resolves an uncertain claimed delivery using authoritative
// evidence only: delivered=true means confirmed delivered; false means proven
// never delivered. A timeout or transport error is NOT proof of non-delivery.
// Do not resolve while an attempt is in flight. After resolving, the latest
// known detector state is reconciled with the confirmed notification state.
func (r *MaintenanceReconciler) ResolveClaim(key MaintenanceDetectorKey, id string, delivered bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	state := r.detectors[key]
	if state == nil || state.pending == nil || !state.claimed || state.pending.ID != id {
		return errors.New("unknown maintenance notification acknowledgment")
	}
	next := *state
	pending := *state.pending
	if delivered {
		next.notifiedKnown, next.notifiedActive = true, pending.Active
	}
	next.pending = nil
	next.claimed = false
	if err := r.reconcileLocked(key, &next); err != nil {
		return err
	}
	*state = next
	return nil
}

// Snapshot returns a deterministic deep copy suitable for JSON persistence.
// The caller must serialize its persistence with all mutations as described in
// Claim. Duplicate delivery after a crash requires downstream ID deduplication.
func (r *MaintenanceReconciler) Snapshot() MaintenanceReconcilerSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	snapshot := MaintenanceReconcilerSnapshot{
		Version: maintenanceReconcilerSnapshotVersion, NextSequence: r.nextSequence,
		Detectors: make([]MaintenanceDetectorSnapshot, 0, len(r.detectors)),
	}
	for key, state := range r.detectors {
		entry := MaintenanceDetectorSnapshot{
			Key: key, DetectorKnown: state.detectorKnown, DetectorActive: state.detectorActive,
			NotifiedKnown: state.notifiedKnown, NotifiedActive: state.notifiedActive,
			Suppressed: state.suppressed, Paused: state.paused, Claimed: state.claimed,
		}
		if state.pending != nil {
			pending := *state.pending
			entry.Pending = &pending
		}
		snapshot.Detectors = append(snapshot.Detectors, entry)
	}
	sort.Slice(snapshot.Detectors, func(i, j int) bool {
		left, right := snapshot.Detectors[i].Key, snapshot.Detectors[j].Key
		if left.Target != right.Target {
			return left.Target < right.Target
		}
		if left.Sender != right.Sender {
			return left.Sender < right.Sender
		}
		return left.Detector < right.Detector
	})
	return snapshot
}

func (r *MaintenanceReconciler) stateLocked(key MaintenanceDetectorKey) (*maintenanceDetectorState, error) {
	if !validMaintenanceDetectorKey(key) {
		return nil, errors.New("invalid maintenance detector identity")
	}
	if state := r.detectors[key]; state != nil {
		return state, nil
	}
	if len(r.detectors) >= maxMaintenanceDetectorStates {
		return nil, errMaintenanceReconcilerFull
	}
	state := &maintenanceDetectorState{}
	r.detectors[key] = state
	return state, nil
}

func validMaintenanceDetectorKey(key MaintenanceDetectorKey) bool {
	return validMaintenanceIdentity(key.Target, maxMaintenanceTargetID) &&
		(key.Sender == "" || validMaintenanceIdentity(key.Sender, maxMaintenanceSenderID)) &&
		validMaintenanceIdentity(key.Detector, maxMaintenanceDetectorID)
}

func maintenancePendingMatches(state *maintenanceDetectorState) bool {
	if state.pending == nil || !state.detectorKnown || state.detectorActive != state.pending.Active {
		return false
	}
	if state.detectorActive {
		return !state.notifiedKnown || !state.notifiedActive
	}
	return state.notifiedKnown && state.notifiedActive
}

func (r *MaintenanceReconciler) discardStaleUnclaimedLocked(state *maintenanceDetectorState) {
	if state.pending != nil && !state.claimed && !maintenancePendingMatches(state) {
		state.pending = nil
	}
}

func (r *MaintenanceReconciler) reconcileLocked(key MaintenanceDetectorKey, state *maintenanceDetectorState) error {
	r.discardStaleUnclaimedLocked(state)
	if state.pending != nil || state.suppressed || state.paused || !state.detectorKnown {
		return nil
	}
	if state.detectorActive {
		if state.notifiedKnown && state.notifiedActive {
			return nil
		}
	} else if !state.notifiedKnown || !state.notifiedActive {
		return nil
	}
	if r.nextSequence == 0 || r.nextSequence == ^uint64(0) {
		return errors.New("maintenance notification sequence exhausted")
	}
	sequence := r.nextSequence
	state.pending = &MaintenanceNotification{
		ID: maintenanceNotificationID(key, sequence), Sequence: sequence, Key: key,
		Active: state.detectorActive, State: maintenanceNotificationState(state.detectorActive),
	}
	r.nextSequence++
	return nil
}

func maintenanceNotificationState(active bool) string {
	if active {
		return "raised"
	}
	return "cleared"
}

func maintenanceNotificationID(key MaintenanceDetectorKey, sequence uint64) string {
	hash := sha256.Sum256([]byte(key.Target + "\x00" + key.Sender + "\x00" + key.Detector))
	return fmt.Sprintf("maintenance-%s-%d", hex.EncodeToString(hash[:]), sequence)
}
