package smokeping

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

const maintenanceStoreLimit = 8 << 20

var (
	// ErrMaintenanceDeliveryUncertain means a previous attempt may have taken
	// effect. Its outcome must be resolved before another attempt.
	ErrMaintenanceDeliveryUncertain = errors.New("maintenance delivery outcome is uncertain")
	errMaintenanceStoreClosed       = errors.New("maintenance store is closed")
)

// DurableMaintenanceReconciler serializes reconciliation and delivery against
// one private checkpoint. It holds an exclusive process lock until Close.
// It is not connected to the alert runtime or a notification transport.
type DurableMaintenanceReconciler struct {
	mu       sync.Mutex
	dir      *os.File
	lock     *os.File
	filename string
	binding  string
	current  *MaintenanceReconciler
	err      error
	closed   bool
}

type maintenanceStoreCheckpoint struct {
	Version    int                           `json:"version"`
	Binding    string                        `json:"binding"`
	Reconciler MaintenanceReconcilerSnapshot `json:"reconciler"`
}

// OpenDurableMaintenanceReconciler opens or creates a checkpoint in an existing
// owner-private directory. The absolute path and directory are operator-owned
// state: use a dedicated directory and never remove or replace its lock file.
// A missing checkpoint with an existing lock fails closed. After a crash,
// claimed notifications remain uncertain, not acknowledged.
// binding must be a lowercase SHA-256 digest covering all detector semantics,
// target/sender identity, recipient destinations and delivery policy. Changing
// the binding rejects the old state rather than risking a false transition.
func OpenDurableMaintenanceReconciler(path, binding string) (*DurableMaintenanceReconciler, error) {
	rawBinding, err := hex.DecodeString(binding)
	if err != nil || len(rawBinding) != 32 || hex.EncodeToString(rawBinding) != binding {
		return nil, errors.New("maintenance checkpoint requires a lowercase SHA-256 configuration binding")
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Base(path) == "." || filepath.Base(path) == "/" {
		return nil, errors.New("maintenance checkpoint requires a clean absolute file path")
	}
	dirFD, err := openMaintenanceStoreDirectory(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("open maintenance checkpoint directory: %w", err)
	}
	dir := os.NewFile(uintptr(dirFD), filepath.Dir(path))
	fail := func(err error) (*DurableMaintenanceReconciler, error) {
		_ = dir.Close()
		return nil, err
	}
	var stat unix.Stat_t
	if err := unix.Fstat(dirFD, &stat); err != nil {
		return fail(err)
	}
	if stat.Uid != uint32(os.Geteuid()) || stat.Mode&0077 != 0 {
		return fail(fmt.Errorf("maintenance checkpoint directory must be owner-private (owner %d, mode %04o)", stat.Uid, stat.Mode&0777))
	}
	name := filepath.Base(path)
	const lockName = ".maintenance.lock"
	if name == lockName {
		return fail(errors.New("maintenance checkpoint path conflicts with lock"))
	}
	lockFD, err := unix.Openat(dirFD, lockName, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	createdLock := err == nil
	if errors.Is(err, os.ErrExist) {
		lockFD, err = unix.Openat(dirFD, lockName, unix.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	}
	if err != nil {
		return fail(fmt.Errorf("open maintenance checkpoint lock: %w", err))
	}
	lock := os.NewFile(uintptr(lockFD), lockName)
	failLocked := func(err error) (*DurableMaintenanceReconciler, error) {
		_ = lock.Close()
		return fail(err)
	}
	if err := validateMaintenanceStoreFile(lockFD); err != nil {
		return failLocked(fmt.Errorf("maintenance checkpoint lock: %w", err))
	}
	if err := unix.Flock(lockFD, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return failLocked(fmt.Errorf("maintenance checkpoint already owned: %w", err))
	}
	store := &DurableMaintenanceReconciler{dir: dir, lock: lock, filename: name, binding: binding}
	fd, err := unix.Openat(dirFD, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		if !createdLock {
			return failLocked(errors.New("maintenance checkpoint missing with existing lock; restore checkpoint or inspect and explicitly reset state"))
		}
		store.current = NewMaintenanceReconciler()
		if err := store.save(store.current.Snapshot()); err != nil {
			return failLocked(fmt.Errorf("initialize maintenance checkpoint: %w", err))
		}
		return store, nil
	}
	if err != nil {
		return failLocked(fmt.Errorf("open maintenance checkpoint: %w", err))
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	if err := validateMaintenanceStoreFile(fd); err != nil {
		return failLocked(fmt.Errorf("maintenance checkpoint: %w", err))
	}
	data, err := io.ReadAll(io.LimitReader(file, maintenanceStoreLimit+1))
	if err != nil {
		return failLocked(err)
	}
	if len(data) > maintenanceStoreLimit {
		return failLocked(errors.New("maintenance checkpoint exceeds size limit"))
	}
	var checkpoint maintenanceStoreCheckpoint
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&checkpoint); err != nil {
		return failLocked(fmt.Errorf("decode maintenance checkpoint: %w", err))
	}
	if decoder.Decode(new(any)) != io.EOF {
		return failLocked(errors.New("trailing maintenance checkpoint data"))
	}
	if checkpoint.Version != 1 || checkpoint.Binding != binding {
		return failLocked(errors.New("maintenance checkpoint version/configuration mismatch"))
	}
	store.current, err = RestoreMaintenanceReconciler(checkpoint.Reconciler)
	if err != nil {
		return failLocked(fmt.Errorf("restore maintenance checkpoint: %w", err))
	}
	return store, nil
}

func openMaintenanceStoreDirectory(path string) (int, error) {
	dir, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	components := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if path == "/" {
		components = nil
	}
	for i := 0; ; i++ {
		var stat unix.Stat_t
		err := unix.Fstat(dir, &stat)
		if err == nil && stat.Uid != 0 && stat.Uid != uint32(os.Geteuid()) {
			err = errors.New("directory must be owned by root or the current user")
		}
		if err == nil && stat.Mode&0022 != 0 && stat.Mode&unix.S_ISVTX == 0 {
			err = errors.New("writable directory must have the sticky bit set")
		}
		if err != nil {
			_ = unix.Close(dir)
			return -1, err
		}
		if i == len(components) {
			return dir, nil
		}
		next, err := unix.Openat(dir, components[i], unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(dir)
		if err != nil {
			return -1, err
		}
		dir = next
	}
}

func validateMaintenanceStoreFile(fd int) error {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0077 != 0 || stat.Uid != uint32(os.Geteuid()) {
		return errors.New("must be an owner-private regular file")
	}
	return nil
}

// save writes and syncs a complete checkpoint before publishing it. Failures
// after rename are uncertain, so callers must close and reopen the store.
func (s *DurableMaintenanceReconciler) save(snapshot MaintenanceReconcilerSnapshot) error {
	data, err := json.Marshal(maintenanceStoreCheckpoint{Version: 1, Binding: s.binding, Reconciler: snapshot})
	if err != nil {
		return err
	}
	if len(data) > maintenanceStoreLimit {
		return errors.New("maintenance checkpoint exceeds size limit")
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	name := ".maintenance-" + hex.EncodeToString(random[:])
	fd, err := unix.Openat(int(s.dir.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(int(s.dir.Fd()), name, 0)
	file := os.NewFile(uintptr(fd), name)
	if err = validateMaintenanceStoreFile(fd); err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = unix.Renameat(int(s.dir.Fd()), name, int(s.dir.Fd()), s.filename)
	}
	if err == nil {
		err = s.dir.Sync()
	}
	return err
}

func (s *DurableMaintenanceReconciler) ready() error {
	if s.closed {
		return errMaintenanceStoreClosed
	}
	return s.err
}

func (s *DurableMaintenanceReconciler) update(fn func(*MaintenanceReconciler) error) error {
	if err := s.ready(); err != nil {
		return err
	}
	next, err := RestoreMaintenanceReconciler(s.current.Snapshot())
	if err != nil {
		return err
	}
	if err = fn(next); err != nil {
		return err
	}
	if err = s.save(next.Snapshot()); err != nil {
		s.err = fmt.Errorf("persist maintenance checkpoint (reopen required): %w", err)
		return s.err
	}
	s.current = next
	return nil
}

// Observe persists a real detector result and its pending transition atomically.
func (s *DurableMaintenanceReconciler) Observe(key MaintenanceDetectorKey, active bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.update(func(r *MaintenanceReconciler) error { return r.Observe(key, active) })
}

// MarkUnknown persists an unknown observation without inferring recovery.
func (s *DurableMaintenanceReconciler) MarkUnknown(key MaintenanceDetectorKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.update(func(r *MaintenanceReconciler) error { return r.MarkUnknown(key) })
}

// SetNotificationSuppressed persists the boundary and any resulting mismatch.
func (s *DurableMaintenanceReconciler) SetNotificationSuppressed(key MaintenanceDetectorKey, suppressed bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.update(func(r *MaintenanceReconciler) error { return r.SetNotificationSuppressed(key, suppressed) })
}

// Attempt persists a claim before invoking deliver, and persists acknowledgment
// only on a nil result. The callback must return nil only after confirmed
// delivery; every error is treated as possibly delivered. An uncertain claim is
// never automatically retried, even if it matches the current detector state.
// The callback runs under the store lock: it must not call store methods.
// In-flight work cannot be retracted. A schedule check outside this method
// cannot enforce a time boundary while waiting for the lock or checkpoint;
// this API is not a time-scheduled delivery gate. This API deliberately does
// not promise automatic progress when a transport cannot resolve outcomes.
func (s *DurableMaintenanceReconciler) Attempt(key MaintenanceDetectorKey, deliver func(MaintenanceNotification) error) (bool, error) {
	if deliver == nil {
		return false, errors.New("maintenance delivery callback is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return false, err
	}
	if _, exists := s.current.UnresolvedClaim(key); exists {
		return false, ErrMaintenanceDeliveryUncertain
	}
	var job MaintenanceNotification
	var offered bool
	err := s.update(func(r *MaintenanceReconciler) error {
		job, offered = r.Claim(key)
		return nil
	})
	if err != nil || !offered {
		return false, err
	}
	if err := deliver(job); err != nil {
		return true, fmt.Errorf("%w: %v", ErrMaintenanceDeliveryUncertain, err)
	}
	if err := s.update(func(r *MaintenanceReconciler) error { return r.Acknowledge(key, job.ID) }); err != nil {
		return true, err
	}
	return true, nil
}

// ResolveClaim requires authoritative proof of delivery or non-delivery.
// Timeouts, process exits, HTTP failures and SMTP errors are not such proof.
func (s *DurableMaintenanceReconciler) ResolveClaim(key MaintenanceDetectorKey, id string, delivered bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.update(func(r *MaintenanceReconciler) error { return r.ResolveClaim(key, id, delivered) })
}

// Snapshot returns the last successfully persisted state.
func (s *DurableMaintenanceReconciler) Snapshot() (MaintenanceReconcilerSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return MaintenanceReconcilerSnapshot{}, err
	}
	return s.current.Snapshot(), nil
}

// Close releases the exclusive owner lock after all operations have completed.
func (s *DurableMaintenanceReconciler) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return errors.Join(s.lock.Close(), s.dir.Close())
}
