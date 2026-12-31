package publicstatus

import (
	"errors"
	"math"
	"sync"
	"time"
)

type Status string

const (
	Unknown  Status = "unknown"
	Healthy  Status = "healthy"
	Warning  Status = "warning"
	Critical Status = "critical"
)

var (
	// ErrInvalidTime indicates a zero, unrepresentable, future sample time or
	// a zero, unrepresentable or regressing current time.
	ErrInvalidTime = errors.New("invalid sample or current time")
	// ErrStale indicates a sample whose age is at least MaxAge.
	ErrStale = errors.New("sample is stale")
)

// Sample identifies its exact configured stream. Nil or invalid metrics are
// treated as missing data. Configured latency is required unless loss alone
// reaches the critical threshold.
type Sample struct {
	Source, Target, Sender string
	Time                   time.Time
	LossPercent            *float64
	LatencyMillis          *float64
}

// Snapshot contains only operator-approved public data.
type Snapshot struct {
	Alias  string `json:"alias"`
	Status Status `json:"status"`
}

type detectorState struct {
	Stable  Status    `json:"stable"`
	Visible bool      `json:"visible"`
	Pending Status    `json:"pending"`
	Count   int       `json:"count"`
	Last    time.Time `json:"last"`
	LastNow time.Time `json:"last_now"`
}

// Detector serializes observations and owns its checkpoint until Close.
type Detector struct {
	mu     sync.Mutex
	config Config
	state  detectorState
	cutoff time.Time
	store  *store
	err    error
	closed bool
}

// Open opens a dedicated absolute checkpoint path in an existing owner-private
// directory. now is the trusted current time. Every open starts unknown and
// requires newly produced samples strictly after now, even after a clean close.
// The old stable severity is retained behind unknown for transition decisions.
func Open(path string, cfg Config, now time.Time) (*Detector, error) {
	return open(path, cfg, now, openStore)
}

func open(path string, cfg Config, now time.Time, opener func(string, Config) (*store, detectorState, error)) (*Detector, error) {
	cfg, err := cfg.normalized()
	if err != nil {
		return nil, err
	}
	if !validTime(now) {
		return nil, ErrInvalidTime
	}
	s, state, err := opener(path, cfg)
	if err != nil {
		return nil, err
	}
	cutoff := now
	if state.Last.After(cutoff) {
		cutoff = state.Last
	}
	if state.LastNow.After(cutoff) {
		cutoff = state.LastNow
	}
	state.Visible, state.Pending, state.Count = false, "", 0
	return &Detector{config: cfg, state: state, cutoff: cutoff, store: s}, nil
}

func rank(s Status) int {
	switch s {
	case Healthy:
		return 0
	case Warning:
		return 1
	case Critical:
		return 2
	default:
		return -1
	}
}

func validMetric(v *float64, max float64) bool {
	return v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v >= 0 && *v <= max
}

func validTime(t time.Time) bool {
	if t.IsZero() {
		return false
	}
	year := t.UTC().Year()
	return year >= 0 && year <= 9999
}

func classify(v float64, t Thresholds) Status {
	if v >= *t.Critical {
		return Critical
	}
	if v >= *t.Warning {
		return Warning
	}
	return Healthy
}

// Observe accepts only a distinct, increasing, recent, nonfuture measurement
// for the configured stream. Duplicate/old or pre-open samples return false,
// nil. Invalid times return ErrInvalidTime; stale samples return ErrStale.
// Invalid identities return errors. A missing measurement is
// accepted as unknown, resets confirmation, and advances the durable cursor.
// Entry counts apply to worsening or initially unknown warning/critical states;
// recovery counts apply to healthy and improving states. Confirmation requires
// consecutive samples with the same resulting severity. A persistence error
// poisons the detector until it is closed and reopened, and its attempted write
// may or may not have reached disk. The supplied now values must be trusted.
func (d *Detector) Observe(sample Sample, now time.Time) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return false, errors.New("detector closed")
	}
	if d.err != nil {
		return false, d.err
	}
	if sample.Source != d.config.Source || sample.Target != d.config.Target || sample.Sender != d.config.Sender {
		return false, errors.New("sample stream mismatch")
	}
	if !validTime(now) || !validTime(sample.Time) || sample.Time.After(now) || now.Before(d.cutoff) ||
		(!d.state.LastNow.IsZero() && now.Before(d.state.LastNow)) {
		return false, ErrInvalidTime
	}
	if !sample.Time.After(d.cutoff) || !sample.Time.After(d.state.Last) {
		return false, nil
	}
	if now.Sub(sample.Time) >= d.config.MaxAge {
		return false, ErrStale
	}
	next := d.state
	if !next.Last.IsZero() && (now.Sub(next.Last) >= d.config.MaxAge || sample.Time.Sub(next.Last) >= d.config.MaxAge) {
		next.Visible, next.Pending, next.Count = false, "", 0
	}
	next.Last, next.LastNow = sample.Time.UTC(), now.UTC()
	desired := Unknown
	if validMetric(sample.LossPercent, 100) {
		desired = classify(*sample.LossPercent, d.config.Loss)
		if d.config.Latency != nil && desired != Critical {
			if !validMetric(sample.LatencyMillis, math.MaxFloat64) {
				desired = Unknown
			} else if latency := classify(*sample.LatencyMillis, *d.config.Latency); rank(latency) > rank(desired) {
				desired = latency
			}
		}
	}
	if desired == Unknown {
		next.Visible, next.Pending, next.Count = false, "", 0
	} else {
		if next.Visible && desired == next.Stable {
			next.Pending, next.Count = "", 0
		} else {
			if next.Pending != desired {
				next.Pending, next.Count = desired, 0
			}
			next.Count++
			required := d.config.EntryConfirmations
			if desired == Healthy || (rank(next.Stable) >= 0 && rank(desired) < rank(next.Stable)) {
				required = d.config.RecoveryConfirmations
			}
			if next.Count >= required {
				next.Stable, next.Visible, next.Pending, next.Count = desired, true, "", 0
			}
		}
	}
	if err := d.commit(next); err != nil {
		return false, err
	}
	return true, nil
}

// MarkUnknown durably hides the stable status and resets pending confirmations
// without changing the stable severity or sample cursor. Subsequent fresh
// samples must reconfirm the status. A failed write poisons the detector until
// Close and reopen, and may or may not have reached disk.
func (d *Detector) MarkUnknown() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("detector closed")
	}
	if d.err != nil {
		return d.err
	}
	next := d.state
	next.Visible, next.Pending, next.Count = false, "", 0
	return d.commit(next)
}

func (d *Detector) commit(next detectorState) error {
	if err := d.store.save(next); err != nil {
		d.err = err
		return err
	}
	d.state = next
	return nil
}

// Snapshot is read-only and never counts a confirmation. Stale data, a clock
// regression, a persistence failure, or a closed detector produce unknown.
func (d *Detector) Snapshot(now time.Time) Snapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	status := Unknown
	if !d.closed && d.err == nil && d.state.Visible && !now.IsZero() &&
		!now.Before(d.state.LastNow) && !now.Before(d.state.Last) &&
		now.Sub(d.state.Last) < d.config.MaxAge {
		status = d.state.Stable
	}
	return Snapshot{Alias: d.config.Alias, Status: status}
}

// Close releases the process lock. Reopening always requires reconfirmation.
func (d *Detector) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	return d.store.close()
}
