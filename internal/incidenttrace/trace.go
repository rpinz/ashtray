// Package incidenttrace provides explicitly requested, local-only diagnostic
// traceroute captures. It does not schedule captures or send them anywhere.
package incidenttrace

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rpinz/ashtray/internal/probe"
)

const (
	maxTargets = 128
	maxHistory = 256
	maxHops    = 64
	maxOutput  = 64 << 10
)

// Resolver must honor cancellation. The standard net.Resolver does.
type Resolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

// Config is local operator configuration, not remote sender input. A target
// must be explicitly present in Targets before a capture can be requested.
type Config struct {
	Executable string
	Targets    map[string]string
	Resolver   Resolver
	Timeout    time.Duration
	DNSTimeout time.Duration
	Cooldown   time.Duration
	Concurrent int
	History    int
	Hops       int
}

type Kind string

const (
	Healthy  Kind = "healthy"
	Incident Kind = "incident"
)

// Hop is unknown when Address is invalid (including nonresponding hops).
type Hop struct {
	TTL     int
	Address netip.Addr
}

type Comparison struct {
	TTL      int
	Previous netip.Addr
	Current  netip.Addr
	// Status is "same", "different", or "unknown"; it does not identify fault.
	Status string
}

type Result struct {
	Target      string
	Kind        Kind
	Started     time.Time
	Finished    time.Time
	Destination netip.Addr
	Hops        []Hop
	Comparison  []Comparison
	// Error is a bounded diagnostic category, never subprocess output.
	Error string
}

var (
	ErrClosed     = errors.New("incident traceroute closed")
	ErrBusy       = errors.New("incident traceroute capacity reached")
	ErrCooldown   = errors.New("incident traceroute cooldown")
	ErrTarget     = errors.New("unknown incident traceroute target")
	ErrKind       = errors.New("invalid incident traceroute transition")
	ErrSuperseded = errors.New("incident traceroute transition superseded")
)

type targetState struct {
	host               string
	last               time.Time
	active             bool
	healthy            []Hop
	healthyDestination netip.Addr
}

type Manager struct {
	mu      sync.Mutex
	cfg     Config
	targets map[string]*targetState
	history []Result
	active  int
	closed  bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// New validates hard limits but performs no lookup, process launch, or traffic.
func New(c Config) (*Manager, error) {
	if !filepath.IsAbs(c.Executable) {
		return nil, errors.New("traceroute executable must be an absolute local path")
	}
	info, err := os.Stat(c.Executable)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return nil, errors.New("traceroute executable must be an executable regular file")
	}
	if len(c.Targets) == 0 || len(c.Targets) > maxTargets ||
		c.Timeout <= 0 || c.Timeout > 30*time.Second ||
		c.DNSTimeout <= 0 || c.DNSTimeout > 5*time.Second || c.DNSTimeout > c.Timeout ||
		c.Cooldown <= 0 || c.Cooldown > 24*time.Hour ||
		c.Concurrent < 1 || c.Concurrent > 16 || c.History < 1 || c.History > maxHistory ||
		c.Hops < 1 || c.Hops > maxHops {
		return nil, errors.New("invalid incident traceroute limits")
	}
	targets := make(map[string]*targetState, len(c.Targets))
	for id, host := range c.Targets {
		if len(id) == 0 || len(id) > 256 || !validHost(host) {
			return nil, errors.New("invalid incident traceroute target")
		}
		targets[id] = &targetState{host: host}
	}
	if c.Resolver == nil {
		c.Resolver = net.DefaultResolver
	}
	// Do not retain the caller-owned map.
	c.Targets = nil
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{cfg: c, targets: targets, ctx: ctx, cancel: cancel}, nil
}

func validHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Zone() == "" && addr.IsValid()
	}
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	host = strings.TrimSuffix(host, ".")
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-') {
				return false
			}
		}
	}
	return true
}

// Capture admits one explicit transition without waiting for DNS or a process.
// The buffered result channel receives exactly one result and is then closed.
// Rejected requests do not start work or consume the cooldown.
func (m *Manager) Capture(ctx context.Context, target string, kind Kind) (<-chan Result, error) {
	return m.captureIfCurrent(ctx, target, kind, nil, 0)
}

// CaptureHealthyIfCurrent discards the healthy baseline if the detector
// generation changes before capture completion. The generation must advance
// synchronously on every aggregate alert transition.
func (m *Manager) CaptureHealthyIfCurrent(ctx context.Context, target string, generation *atomic.Uint64, expected uint64) (<-chan Result, error) {
	if generation == nil || expected == 0 {
		return nil, errors.New("invalid healthy transition generation")
	}
	return m.captureIfCurrent(ctx, target, Healthy, generation, expected)
}

func (m *Manager) captureIfCurrent(ctx context.Context, target string, kind Kind, generation *atomic.Uint64, expected uint64) (<-chan Result, error) {
	if ctx == nil {
		return nil, errors.New("nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if kind != Healthy && kind != Incident {
		return nil, ErrKind
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrClosed
	}
	if generation != nil && generation.Load() != expected {
		return nil, ErrSuperseded
	}
	t, ok := m.targets[target]
	if !ok {
		return nil, ErrTarget
	}
	now := time.Now()
	if t.active || m.active >= m.cfg.Concurrent {
		return nil, ErrBusy
	}
	if !t.last.IsZero() && now.Sub(t.last) < m.cfg.Cooldown {
		return nil, ErrCooldown
	}
	t.active, t.last = true, now
	m.active++
	m.wg.Add(1)
	out := make(chan Result, 1)
	baseline := append([]Hop(nil), t.healthy...)
	baselineDestination := t.healthyDestination
	go m.capture(ctx, target, t.host, kind, now, baseline, baselineDestination, generation, expected, out)
	return out, nil
}

func (m *Manager) capture(caller context.Context, target, host string, kind Kind, started time.Time, baseline []Hop, baselineDestination netip.Addr, generation *atomic.Uint64, expected uint64, out chan<- Result) {
	defer m.wg.Done()
	ctx, cancel := context.WithTimeout(m.ctx, m.cfg.Timeout)
	stop := context.AfterFunc(caller, cancel)
	if caller.Err() != nil {
		cancel()
	}
	defer cancel()
	defer stop()
	r := Result{Target: target, Kind: kind, Started: started}
	r.Destination, r.Error = m.resolve(ctx, host)
	if r.Error == "" {
		r.Hops, r.Error = m.trace(ctx, r.Destination)
	}
	if r.Error == "" && kind == Incident && r.Destination == baselineDestination && len(baseline) != 0 {
		r.Comparison = compare(baseline, r.Hops)
	}
	r.Finished = time.Now()
	m.mu.Lock()
	t := m.targets[target]
	if r.Error == "" && (ctx.Err() != nil || caller.Err() != nil) {
		r.Error = "capture timed out or cancelled"
	}
	if r.Error == "" && generation != nil && generation.Load() != expected {
		r.Error = "capture superseded by newer alert transition"
	}
	if r.Error != "" {
		r.Comparison = nil
	}
	if r.Error == "" && kind == Healthy {
		t.healthy = append([]Hop(nil), r.Hops...)
		t.healthyDestination = r.Destination
	}
	t.active = false
	m.active--
	if len(m.history) == m.cfg.History {
		copy(m.history, m.history[1:])
		m.history = m.history[:len(m.history)-1]
	}
	m.history = append(m.history, clone(r))
	m.mu.Unlock()
	out <- r
	close(out)
}

func (m *Manager) resolve(ctx context.Context, host string) (netip.Addr, string) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap(), ""
	}
	dnsCtx, cancel := context.WithTimeout(ctx, m.cfg.DNSTimeout)
	defer cancel()
	addresses, err := m.cfg.Resolver.LookupNetIP(dnsCtx, "ip", host)
	if err != nil || dnsCtx.Err() != nil {
		return netip.Addr{}, "lookup failed or cancelled"
	}
	for _, addr := range addresses {
		if addr.IsValid() && addr.Zone() == "" {
			return addr.Unmap(), ""
		}
	}
	return netip.Addr{}, "lookup returned no address"
}

type limitedOutput struct {
	buf      []byte
	overflow bool
}

func (w *limitedOutput) Write(p []byte) (int, error) {
	n := len(p)
	left := maxOutput - len(w.buf)
	if len(p) > left {
		w.overflow = true
		p = p[:left]
	}
	w.buf = append(w.buf, p...)
	return n, nil
}

func (m *Manager) trace(ctx context.Context, destination netip.Addr) ([]Hop, string) {
	family := "-6"
	if destination.Is4() {
		family = "-4"
	}
	cmd := probe.NewCommand(ctx, m.cfg.Executable, "-n", family, "-q", "1", "-w", "1", "-m", strconv.Itoa(m.cfg.Hops), destination.String())
	var stdout, stderr limitedOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := probe.RunCommand(ctx, cmd)
	if probe.HasCleanupError(err) {
		return nil, "process cleanup failed"
	}
	if ctx.Err() != nil {
		return nil, "capture timed out or cancelled"
	}
	if stdout.overflow || stderr.overflow {
		return nil, "traceroute output exceeded limit"
	}
	if err != nil {
		return nil, "traceroute failed"
	}
	hops := parseHops(string(stdout.buf), m.cfg.Hops)
	if len(hops) == 0 {
		return nil, "traceroute returned no hops"
	}
	return hops, ""
}

func parseHops(output string, limit int) []Hop {
	hops := make([]Hop, limit)
	highest := 0
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		ttl, err := strconv.Atoi(fields[0])
		if err != nil || ttl < 1 || ttl > limit {
			continue
		}
		hops[ttl-1].TTL = ttl
		if ttl > highest {
			highest = ttl
		}
		for _, field := range fields[1:] {
			addr, err := netip.ParseAddr(strings.Trim(field, "()"))
			if err == nil && addr.Zone() == "" {
				hops[ttl-1].Address = addr.Unmap()
				break
			}
		}
	}
	for i := 0; i < highest; i++ {
		hops[i].TTL = i + 1
	}
	return hops[:highest]
}

func compare(previous, current []Hop) []Comparison {
	n := len(previous)
	if len(current) > n {
		n = len(current)
	}
	out := make([]Comparison, n)
	for i := range out {
		c := Comparison{TTL: i + 1, Status: "unknown"}
		if i < len(previous) {
			c.Previous = previous[i].Address
		}
		if i < len(current) {
			c.Current = current[i].Address
		}
		if c.Previous.IsValid() && c.Current.IsValid() {
			c.Status = "same"
			if c.Previous != c.Current {
				c.Status = "different"
			}
		}
		out[i] = c
	}
	return out
}

func clone(r Result) Result {
	r.Hops = append([]Hop(nil), r.Hops...)
	r.Comparison = append([]Comparison(nil), r.Comparison...)
	return r
}

// History returns a private snapshot in oldest-first order.
func (m *Manager) History() []Result {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Result, len(m.history))
	for i, r := range m.history {
		out[i] = clone(r)
	}
	return out
}

// Close cancels all admitted work and waits for owned processes to be reaped.
// Resolvers supplied in Config must honor context cancellation.
func (m *Manager) Close() {
	m.mu.Lock()
	if !m.closed {
		m.closed = true
		m.cancel()
	}
	m.mu.Unlock()
	m.wg.Wait()
}
