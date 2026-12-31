package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/publicstatus"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/web"
)

type publicStatusKey struct {
	source, sender string
}

type publicStatusEvent struct {
	sample     publicstatus.Sample
	generation uint64
	invalidate bool
}

type publicStatusStream struct {
	selection    publicStatusSelection
	detector     *publicstatus.Detector
	queue        chan publicStatusEvent
	stop         chan struct{}
	done         chan struct{}
	closeErr     error
	disabled     atomic.Bool
	generation   atomic.Uint64
	applied      atomic.Uint64
	lastQueued   atomic.Int64
	ignoreBefore atomic.Int64
	mu           sync.RWMutex
	status       publicstatus.Status
	last         time.Time
	updated      time.Time
}

type publicStatusRuntime struct {
	streams []*publicStatusStream
	byKey   map[publicStatusKey]*publicStatusStream
}

func newPublicStatusRuntime(cfg Config, selections []publicStatusSelection) *publicStatusRuntime {
	if len(selections) == 0 {
		return nil
	}
	runtime := &publicStatusRuntime{byKey: make(map[publicStatusKey]*publicStatusStream, len(selections))}
	for _, selection := range selections {
		stream := &publicStatusStream{selection: selection, status: publicstatus.Unknown}
		runtime.streams = append(runtime.streams, stream)
		runtime.byKey[publicStatusKey{selection.source, selection.sender}] = stream
		_, err := publicstatus.EnsureStateDir(cfg.RuntimeDir, selection.config)
		var path string
		if err == nil {
			path, err = publicstatus.StatePath(cfg.RuntimeDir, selection.config)
		}
		if err == nil {
			stream.detector, err = publicstatus.Open(path, selection.config, time.Now())
		}
		if err != nil {
			stream.disabled.Store(true)
			logging.Printf("ashtray.publicstatus", "ERROR", "public status %q checkpoint unavailable; check configuration, permissions, state and lock", selection.config.Alias)
			continue
		}
		stream.queue, stream.stop, stream.done = make(chan publicStatusEvent, 32), make(chan struct{}), make(chan struct{})
		go stream.run()
	}
	return runtime
}

func (s *publicStatusStream) run() {
	defer close(s.done)
	defer func() {
		s.closeErr = s.detector.Close()
		if s.closeErr != nil {
			logging.Printf("ashtray.publicstatus", "ERROR", "public status checkpoint close failed")
		}
	}()
	for {
		select {
		case <-s.stop:
			return
		case event := <-s.queue:
			if s.disabled.Load() {
				continue
			}
			if event.invalidate {
				if event.generation <= s.applied.Load() {
					continue
				}
				if err := s.detector.MarkUnknown(); err != nil {
					s.disabled.Store(true)
					logging.Printf("ashtray.publicstatus", "ERROR", "public status %q checkpoint failed during invalidation", s.selection.config.Alias)
					continue
				}
				s.mu.Lock()
				s.status = publicstatus.Unknown
				s.mu.Unlock()
				s.applied.Store(event.generation)
				continue
			}
			if event.generation != s.generation.Load() || event.sample.Time.UnixNano() <= s.ignoreBefore.Load() {
				continue
			}
			sample := event.sample
			now := time.Now()
			accepted, err := s.detector.Observe(sample, now)
			if err != nil {
				if errors.Is(err, publicstatus.ErrStale) {
					continue
				}
				if errors.Is(err, publicstatus.ErrInvalidTime) {
					if err := s.detector.MarkUnknown(); err == nil {
						s.mu.Lock()
						s.status = publicstatus.Unknown
						s.mu.Unlock()
						continue
					}
				}
				s.disabled.Store(true)
				logging.Printf("ashtray.publicstatus", "ERROR", "public status %q observation failed; check checkpoint and clock", s.selection.config.Alias)
				continue
			}
			if accepted {
				status := s.detector.Snapshot(now).Status
				s.mu.Lock()
				s.status, s.last, s.updated = status, sample.Time, now
				s.mu.Unlock()
			}
		}
	}
}

func (p *publicStatusRuntime) observe(source, sender string, msg message.Message) {
	if p == nil {
		return
	}
	s := p.byKey[publicStatusKey{source, sender}]
	if s == nil || s.detector == nil || s.disabled.Load() {
		return
	}
	var loss, median *float64
	if msg.Type == "fping" && len(msg.Data) == 1 && msg.Data[0]["host"] == s.selection.host {
		row := msg.Data[0]
		if value, err := message.Number(row["loss"]); err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 && value <= 1 {
			value *= 100
			loss = &value
		}
		if value, err := message.Number(row["median"]); err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0 {
			median = &value
		}
	}
	if math.IsNaN(msg.TS) || math.IsInf(msg.TS, 0) || msg.TS <= 0 || msg.TS > float64(math.MaxInt64)/float64(time.Second) {
		logging.Printf("ashtray.publicstatus", "ERROR", "public status %q has an invalid sample time", s.selection.config.Alias)
		p.markUnknown(source, sender)
		return
	}
	sample := publicstatus.Sample{Source: s.selection.config.Source, Target: s.selection.config.Target,
		Sender: s.selection.config.Sender, Time: time.Unix(0, int64(msg.TS*float64(time.Second))),
		LossPercent: loss, LatencyMillis: median}
	now := time.Now()
	if sample.Time.After(now) {
		p.markUnknown(source, sender)
		return
	}
	if now.Sub(sample.Time) >= s.selection.config.MaxAge {
		return
	}
	stamp := sample.Time.UnixNano()
	generation := s.generation.Load()
	if stamp <= s.ignoreBefore.Load() {
		return
	}
	for {
		previous := s.lastQueued.Load()
		if stamp <= previous {
			return
		}
		if s.lastQueued.CompareAndSwap(previous, stamp) {
			break
		}
	}
	select {
	case s.queue <- publicStatusEvent{sample: sample, generation: generation}:
	default:
		s.disabled.Store(true)
		logging.Printf("ashtray.publicstatus", "ERROR", "public status %q queue full; restart after investigating checkpoint latency", s.selection.config.Alias)
	}
}

func (p *publicStatusRuntime) markUnknown(source, sender string) {
	if p == nil {
		return
	}
	s := p.byKey[publicStatusKey{source, sender}]
	if s == nil || s.detector == nil || s.disabled.Load() {
		return
	}
	now := time.Now().UnixNano()
	for {
		previous := s.ignoreBefore.Load()
		if now <= previous || s.ignoreBefore.CompareAndSwap(previous, now) {
			break
		}
	}
	generation := s.generation.Add(1)
	select {
	case s.queue <- publicStatusEvent{invalidate: true, generation: generation}:
	default:
		s.disabled.Store(true)
		logging.Printf("ashtray.publicstatus", "ERROR", "public status %q queue full; restart after investigating checkpoint latency", s.selection.config.Alias)
	}
}

func (p *publicStatusRuntime) observeRemote(source, sender, host string, stamp int64, values []string) {
	if p == nil || p.byKey[publicStatusKey{source, sender}] == nil {
		return
	}
	msg, err := smokeping.RemoteAlertMessage(source, host, stamp, values)
	if err != nil {
		msg = message.Message{Type: "fping", Source: source, TS: float64(stamp)}
	}
	p.observe(source, sender, msg)
}

func (s *publicStatusStream) statusAt(now time.Time) string {
	if s.disabled.Load() || s.generation.Load() != s.applied.Load() {
		return string(publicstatus.Unknown)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.last.IsZero() || now.Before(s.updated) || now.Before(s.last) || now.Sub(s.last) >= s.selection.config.MaxAge {
		return string(publicstatus.Unknown)
	}
	return string(s.status)
}

func (p *publicStatusRuntime) snapshot(ctx context.Context, dashboard *web.Dashboard, maintenance *MaintenancePause) (web.PublicStatusPage, error) {
	if p == nil || dashboard == nil {
		return web.PublicStatusPage{}, errors.New("public status unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	historyEnd := time.Now()
	page := web.PublicStatusPage{Targets: make([]web.PublicStatusTarget, 0, len(p.streams))}
	for _, stream := range p.streams {
		selection := stream.selection
		source := selection.source
		if selection.sender != "" {
			source += "~" + selection.sender
		}
		history, partial := dashboard.PublicSmokeHistory(ctx, source, selection.host, historyEnd, selection.interval+selection.interval/2)
		page.Targets = append(page.Targets, web.PublicStatusTarget{Alias: selection.config.Alias, History: history, Partial: partial})
	}
	status := p.statusSnapshot(maintenance, time.Now())
	page.AsOf = status.AsOf
	for i := range page.Targets {
		page.Targets[i].Status = status.Targets[i].Status
		page.Targets[i].MaintenanceNotice = status.Targets[i].MaintenanceNotice
	}
	return page, nil
}

func (p *publicStatusRuntime) statusSnapshot(maintenance *MaintenancePause, now time.Time) web.PublicStatusPage {
	page := web.PublicStatusPage{AsOf: now, Targets: make([]web.PublicStatusTarget, 0, len(p.streams))}
	for _, stream := range p.streams {
		selection := stream.selection
		target := web.PublicStatusTarget{Alias: selection.config.Alias, Status: stream.statusAt(now)}
		if maintenance != nil && maintenance.plan != nil {
			decision := maintenance.plan.DecisionAt(selection.path, selection.sender, now)
			if len(decision.ActiveWindows) != 0 {
				target.Status = "maintenance"
			}
			if boundary, ok := maintenance.plan.NextBoundaryAfter(selection.path, selection.sender, now); ok {
				target.MaintenanceNotice = fmt.Sprintf("Next scheduled maintenance change: %s.", boundary.UTC().Format(time.RFC3339))
			}
		}
		page.Targets = append(page.Targets, target)
	}
	return page
}

func (p *publicStatusRuntime) close() error {
	if p == nil {
		return nil
	}
	for _, stream := range p.streams {
		if stream.stop != nil {
			close(stream.stop)
		}
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	var result error
	for _, stream := range p.streams {
		if stream.done == nil {
			continue
		}
		select {
		case <-stream.done:
			if stream.closeErr != nil {
				result = errors.Join(result, fmt.Errorf("public status checkpoint close: %w", stream.closeErr))
			}
		case <-timer.C:
			return errors.Join(result, fmt.Errorf("%w: public status checkpoint did not stop", ErrShutdownIncomplete))
		}
	}
	return result
}
