package smokeping

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// ReceiverMaintenanceBarrierConfig binds one immutable planned window and one
// nonzero sender generation to a dedicated receiver checkpoint.
type ReceiverMaintenanceBarrierConfig struct {
	Sender, Target, Window string
	Host                   string
	Start, End             time.Time
	Generation             uint64
	Binding                string
}

type receiverBarrierCheckpoint struct {
	Version      int    `json:"version"`
	Binding      string `json:"binding"`
	Phase        string `json:"phase"`
	Acknowledged bool   `json:"acknowledged"`
}

// ReceiverMaintenanceBarrier is a durable building block, not a control
// protocol. The owner must serialize all journal updates with this barrier and make the
// reset callback durable, idempotent, and atomic with its own generation
// cutoff. The checkpoint must not be removed while related state exists.
type ReceiverMaintenanceBarrier struct {
	mu       sync.Mutex
	config   ReceiverMaintenanceBarrierConfig
	state    receiverBarrierCheckpoint
	dir      *os.File
	lock     *os.File
	filename string
	err      error
	closed   bool
}

// OpenReceiverMaintenanceBarrier opens a single-owner checkpoint. Reopening
// with changed configuration, or with a lock but no checkpoint, fails closed.
func OpenReceiverMaintenanceBarrier(path string, cfg ReceiverMaintenanceBarrierConfig) (*ReceiverMaintenanceBarrier, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Base(path) == "." || filepath.Base(path) == "/" ||
		cfg.Generation == 0 || !safeName.MatchString(cfg.Sender) || !validSlavePath(cfg.Target) ||
		len(cfg.Host) > 1024 || strings.ContainsAny(cfg.Host, "\x00\r\n") {
		return nil, errors.New("invalid receiver maintenance barrier identity or path")
	}
	if cfg.Binding != "" {
		binding, err := hex.DecodeString(cfg.Binding)
		if err != nil || len(binding) != sha256.Size || hex.EncodeToString(binding) != cfg.Binding {
			return nil, errors.New("invalid receiver maintenance barrier extra binding")
		}
	}
	_, err := NewMaintenancePlan(MaintenanceConfig{Enabled: true, Windows: []MaintenanceWindow{{
		ID: cfg.Window, Start: cfg.Start, End: cfg.End, Targets: []string{cfg.Target},
		Senders: []string{cfg.Sender}, Action: MaintenancePauseMeasurements,
	}}})
	if err != nil {
		return nil, fmt.Errorf("invalid receiver maintenance barrier window: %w", err)
	}
	cfg.Start, cfg.End = cfg.Start.UTC(), cfg.End.UTC()
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(encoded)
	binding := hex.EncodeToString(digest[:])
	fd, err := openMaintenanceStoreDirectory(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("open receiver maintenance barrier directory: %w", err)
	}
	dir := os.NewFile(uintptr(fd), filepath.Dir(path))
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Uid != uint32(os.Geteuid()) || stat.Mode&0077 != 0 {
		_ = dir.Close()
		return nil, errors.New("receiver maintenance barrier directory must be owner-private")
	}
	name := filepath.Base(path)
	lockFD, err := unix.Openat(fd, name+".lock", unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	createdLock := err == nil
	if errors.Is(err, os.ErrExist) {
		lockFD, err = unix.Openat(fd, name+".lock", unix.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	}
	if err != nil {
		_ = dir.Close()
		return nil, fmt.Errorf("open receiver maintenance barrier lock: %w", err)
	}
	lock := os.NewFile(uintptr(lockFD), name+".lock")
	fail := func(err error) (*ReceiverMaintenanceBarrier, error) {
		_ = lock.Close()
		_ = dir.Close()
		return nil, err
	}
	if err := validateMaintenanceStoreFile(lockFD); err != nil {
		return fail(err)
	}
	if err := unix.Flock(lockFD, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fail(fmt.Errorf("receiver maintenance barrier already owned: %w", err))
	}
	b := &ReceiverMaintenanceBarrier{config: cfg, dir: dir, lock: lock, filename: name,
		state: receiverBarrierCheckpoint{Version: 1, Binding: binding, Phase: "idle"}}
	stateFD, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		if !createdLock {
			return fail(errors.New("receiver maintenance barrier missing with existing lock"))
		}
		if err := b.save(b.state); err != nil {
			return fail(err)
		}
		return b, nil
	}
	if err != nil {
		return fail(err)
	}
	file := os.NewFile(uintptr(stateFD), name)
	defer file.Close()
	if err := validateMaintenanceStoreFile(stateFD); err != nil {
		return fail(err)
	}
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil || len(data) > 4096 {
		return fail(errors.New("invalid receiver maintenance barrier checkpoint"))
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&b.state); err != nil || decoder.Decode(new(any)) != io.EOF ||
		b.state.Version != 1 || b.state.Binding != binding ||
		(b.state.Phase != "idle" && b.state.Phase != "pending" && b.state.Phase != "paused" &&
			b.state.Phase != "resuming" && b.state.Phase != "resumed") ||
		(b.state.Phase != "paused" && b.state.Phase != "resuming" && b.state.Phase != "resumed" && b.state.Acknowledged) ||
		((b.state.Phase == "resuming" || b.state.Phase == "resumed") && !b.state.Acknowledged) {
		return fail(errors.New("invalid or incompatible receiver maintenance barrier checkpoint"))
	}
	return b, nil
}

// Resume persists a post-window intent before writing an idempotent closing
// gap marker. The marker must be durably committed before observations resume.
func (b *ReceiverMaintenanceBarrier) Resume(now time.Time, closeGap func(ReceiverMaintenanceBarrierConfig) error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.ready(); err != nil {
		return err
	}
	if now.IsZero() || now.Before(b.config.End) || closeGap == nil || !b.state.Acknowledged ||
		(b.state.Phase != "paused" && b.state.Phase != "resuming" && b.state.Phase != "resumed") {
		return errors.New("receiver maintenance barrier cannot resume")
	}
	if b.state.Phase == "paused" {
		next := b.state
		next.Phase = "resuming"
		if err := b.commit(next); err != nil {
			return err
		}
	}
	if b.state.Phase == "resuming" {
		if err := closeGap(b.config); err != nil {
			return fmt.Errorf("close receiver maintenance gap: %w", err)
		}
		next := b.state
		next.Phase = "resumed"
		return b.commit(next)
	}
	return nil
}

func (b *ReceiverMaintenanceBarrier) save(state receiverBarrierCheckpoint) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	name := ".barrier-" + hex.EncodeToString(random[:])
	dirFD := int(b.dir.Fd())
	fd, err := unix.Openat(dirFD, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(dirFD, name, 0)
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
		err = unix.Renameat(dirFD, name, dirFD, b.filename)
	}
	if err == nil {
		err = b.dir.Sync()
	}
	return err
}

func (b *ReceiverMaintenanceBarrier) commit(state receiverBarrierCheckpoint) error {
	if err := b.save(state); err != nil {
		b.err = fmt.Errorf("persist receiver maintenance barrier (reopen required): %w", err)
		return b.err
	}
	b.state = state
	return nil
}

func (b *ReceiverMaintenanceBarrier) ready() error {
	if b.closed {
		return errors.New("receiver maintenance barrier is closed")
	}
	return b.err
}

// Begin persists the barrier intent before calling reset. Reset must durably
// invalidate the receiver detector history and establish this generation's
// replay cutoff in the same journal/alert transaction. It must be idempotent.
// A failed or interrupted reset remains pending and can be retried, including
// after expiry; in that case no new pause acknowledgement is issued.
func (b *ReceiverMaintenanceBarrier) Begin(now time.Time, reset func(ReceiverMaintenanceBarrierConfig) error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.ready(); err != nil {
		return err
	}
	if now.IsZero() || reset == nil || now.Before(b.config.Start) {
		return errors.New("receiver maintenance barrier requires a started window and reset callback")
	}
	if b.state.Phase == "idle" {
		if !now.Before(b.config.End) {
			return errors.New("receiver maintenance barrier window has ended")
		}
		next := b.state
		next.Phase = "pending"
		if err := b.commit(next); err != nil {
			return err
		}
	}
	if b.state.Phase == "pending" {
		if err := reset(b.config); err != nil {
			return fmt.Errorf("reset receiver maintenance detector: %w", err)
		}
		next := b.state
		next.Phase = "paused"
		if err := b.commit(next); err != nil {
			return err
		}
	}
	if !now.Before(b.config.End) {
		return errors.New("receiver maintenance barrier window has ended")
	}
	return nil
}

// Acknowledge records a sender acknowledgement already authenticated and
// durably recorded by the caller. This method does not authenticate messages.
func (b *ReceiverMaintenanceBarrier) Acknowledge(now time.Time, generation uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.ready(); err != nil {
		return err
	}
	if b.state.Phase != "paused" || generation != b.config.Generation || now.IsZero() ||
		now.Before(b.config.Start) || !now.Before(b.config.End) {
		return errors.New("invalid receiver maintenance sender acknowledgement")
	}
	if b.state.Acknowledged {
		return nil
	}
	next := b.state
	next.Acknowledged = true
	return b.commit(next)
}

// ApplySample serializes a generation-tagged observation with the barrier.
// Before the window only the preceding generation is accepted; after expiry
// only the acknowledged new generation is accepted after Resume completes. apply must itself
// durably deduplicate and journal the observation. Rejected observations never
// call apply and must not be treated as clears.
func (b *ReceiverMaintenanceBarrier) ApplySample(now time.Time, generation uint64, apply func() error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.ready(); err != nil {
		return err
	}
	if now.IsZero() || apply == nil {
		return errors.New("receiver maintenance barrier rejects sample")
	}
	before := b.state.Phase == "idle" && now.Before(b.config.Start) && generation == b.config.Generation-1
	after := b.state.Phase == "resumed" && b.state.Acknowledged && !now.Before(b.config.End) && generation == b.config.Generation
	if !before && !after {
		return errors.New("receiver maintenance barrier rejects sample")
	}
	return apply()
}

// Close releases the exclusive checkpoint lock.
func (b *ReceiverMaintenanceBarrier) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	return errors.Join(b.lock.Close(), b.dir.Close())
}
