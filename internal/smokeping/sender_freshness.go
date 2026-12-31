package smokeping

import (
	"errors"
	"sync"
	"time"
)

type SenderFreshnessStatus string

const (
	SenderUnknown SenderFreshnessStatus = "unknown"
	SenderFresh   SenderFreshnessStatus = "fresh"
	SenderStale   SenderFreshnessStatus = "stale"

	// MaxSenderFreshnessThreshold bounds an explicitly configured threshold.
	MaxSenderFreshnessThreshold = 30 * 24 * time.Hour
)

// SenderFreshness tracks measurement age, not reachability or target health.
type SenderFreshness struct {
	mu               sync.Mutex
	started          time.Time
	threshold        time.Duration
	latest           time.Time
	maintenanceStart time.Time
	maintenanceEnd   time.Time
}

// SetMaintenanceWindow marks the selected sender unknown from the start until
// a post-window observation is accepted by the coordinated receiver barrier.
func (f *SenderFreshness) SetMaintenanceWindow(start, end time.Time) error {
	if start.IsZero() || !end.After(start) {
		return errors.New("invalid sender maintenance window")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.maintenanceStart, f.maintenanceEnd = start, end
	return nil
}

// NewSenderFreshness uses three effective probe intervals as the threshold.
func NewSenderFreshness(started time.Time, interval time.Duration) (*SenderFreshness, error) {
	if started.IsZero() || interval <= 0 || interval > time.Duration(1<<63-1)/3 {
		return nil, errors.New("invalid sender freshness interval or start time")
	}
	return &SenderFreshness{started: started, threshold: 3 * interval}, nil
}

// NewSenderFreshnessWithThreshold overrides the freshness threshold, which
// must be at least one effective probe interval and at most 30 days. This
// changes only freshness classification, never the probe schedule.
func NewSenderFreshnessWithThreshold(started time.Time, interval, threshold time.Duration) (*SenderFreshness, error) {
	if started.IsZero() || interval <= 0 || threshold < interval || threshold > MaxSenderFreshnessThreshold {
		return nil, errors.New("invalid sender freshness threshold, interval or start time")
	}
	return &SenderFreshness{started: started, threshold: threshold}, nil
}

// Observe accepts only recent, non-future measurement timestamps.
func (f *SenderFreshness) Observe(sample, now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if sample.IsZero() || now.IsZero() || sample.After(now) ||
		now.Sub(sample) >= f.threshold || !sample.After(f.latest) {
		return false
	}
	f.latest = sample
	return true
}

func (f *SenderFreshness) Status(now time.Time) SenderFreshnessStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.maintenanceStart.IsZero() && !now.Before(f.maintenanceStart) &&
		(now.Before(f.maintenanceEnd) || !f.latest.After(f.maintenanceEnd)) {
		return SenderUnknown
	}
	if !f.latest.IsZero() {
		if f.latest.After(now) {
			return SenderUnknown
		}
		if now.Sub(f.latest) < f.threshold {
			return SenderFresh
		}
	}
	if f.latest.IsZero() && (now.Before(f.started) || now.Sub(f.started) < f.threshold) {
		return SenderUnknown
	}
	return SenderStale
}
