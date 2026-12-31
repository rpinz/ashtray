package incidenttrace

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type resolverFunc func(context.Context, string, string) ([]netip.Addr, error)

func (f resolverFunc) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return f(ctx, network, host)
}

func fixture(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "traceroute")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func config(executable string) Config {
	return Config{
		Executable: executable, Targets: map[string]string{"a": "192.0.2.1"},
		Timeout: 2 * time.Second, DNSTimeout: time.Second, Cooldown: time.Nanosecond,
		Concurrent: 2, History: 3, Hops: 5,
	}
}

func capture(t *testing.T, m *Manager, ctx context.Context, target string, kind Kind) Result {
	t.Helper()
	ch, err := m.Capture(ctx, target, kind)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-ch:
		return r
	case <-time.After(4 * time.Second):
		t.Fatal("capture did not finish")
		return Result{}
	}
}

func TestNoAutomaticWorkAndPathComparison(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "calls")
	exe := fixture(t, `echo "$*" >> "`+marker+`"
if [ "$(wc -l < "`+marker+`")" -eq 1 ]; then
  printf 'traceroute header\n 1 192.0.2.10 1 ms\n 2 * * *\n 4 192.0.2.40 2 ms\n'
else
  printf ' 1 192.0.2.10 1 ms\n 2 192.0.2.20 1 ms\n 3 *\n 4 192.0.2.41 2 ms\n'
fi`)
	m, err := New(config(exe))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("constructor launched process: %v", err)
	}
	healthy := capture(t, m, context.Background(), "a", Healthy)
	if healthy.Error != "" || len(healthy.Hops) != 4 || healthy.Hops[1].Address.IsValid() || healthy.Hops[2].Address.IsValid() {
		t.Fatalf("healthy result: %+v", healthy)
	}
	incident := capture(t, m, context.Background(), "a", Incident)
	if incident.Error != "" || len(incident.Comparison) != 4 {
		t.Fatalf("incident result: %+v", incident)
	}
	var statuses []string
	for _, c := range incident.Comparison {
		statuses = append(statuses, c.Status)
	}
	if !reflect.DeepEqual(statuses, []string{"same", "unknown", "unknown", "different"}) {
		t.Fatalf("statuses: %v", statuses)
	}
	args, err := os.ReadFile(marker)
	if err != nil || !strings.Contains(string(args), "-n -4 -q 1 -w 1 -m 5 192.0.2.1") {
		t.Fatalf("arguments: %q, %v", args, err)
	}
	incident.Hops[0].Address = netip.MustParseAddr("203.0.113.8")
	history := m.History()
	history[1].Comparison[0].Status = "altered"
	if got := m.History()[1]; got.Hops[0].Address.String() != "192.0.2.10" || got.Comparison[0].Status != "same" {
		t.Fatalf("history not isolated: %+v", got)
	}
}

func TestResolutionFamiliesAndBaselineDestination(t *testing.T) {
	var mu sync.Mutex
	address := netip.MustParseAddr("2001:db8::1")
	resolver := resolverFunc(func(_ context.Context, network, host string) ([]netip.Addr, error) {
		if network != "ip" || host != "example.test" {
			t.Errorf("unexpected lookup %s %s", network, host)
		}
		mu.Lock()
		defer mu.Unlock()
		return []netip.Addr{address}, nil
	})
	marker := filepath.Join(t.TempDir(), "args")
	exe := fixture(t, `echo "$*" >> "`+marker+`"; printf '1 2001:db8::a 1 ms\n'`)
	c := config(exe)
	c.Targets["a"], c.Resolver = "example.test", resolver
	m, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if r := capture(t, m, context.Background(), "a", Healthy); r.Error != "" {
		t.Fatal(r.Error)
	}
	mu.Lock()
	address = netip.MustParseAddr("192.0.2.9")
	mu.Unlock()
	r := capture(t, m, context.Background(), "a", Incident)
	if r.Error != "" || len(r.Comparison) != 0 || r.Destination.String() != "192.0.2.9" {
		t.Fatalf("changed destination: %+v", r)
	}
	args, err := os.ReadFile(marker)
	if err != nil || !strings.Contains(string(args), "-6 -q 1") || !strings.Contains(string(args), "-4 -q 1") {
		t.Fatalf("family flags: %s %v", args, err)
	}
}

func TestAdmissionCancellationAndBoundedHistory(t *testing.T) {
	entered := make(chan struct{}, 1)
	resolver := resolverFunc(func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	c := config(fixture(t, `printf '1 192.0.2.1 1 ms\n'`))
	c.Targets = map[string]string{"a": "example.test", "b": "192.0.2.2"}
	c.Resolver, c.Concurrent, c.Cooldown, c.History = resolver, 1, time.Hour, 1
	m, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := m.Capture(ctx, "a", Incident)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("lookup not started")
	}
	if _, err := m.Capture(context.Background(), "b", Incident); !errors.Is(err, ErrBusy) {
		t.Fatalf("capacity: %v", err)
	}
	cancel()
	select {
	case r := <-ch:
		if r.Error == "" {
			t.Fatal("cancelled lookup succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled lookup did not finish")
	}
	if _, err := m.Capture(context.Background(), "a", Incident); !errors.Is(err, ErrCooldown) {
		t.Fatalf("cooldown: %v", err)
	}
	if r := capture(t, m, context.Background(), "b", Healthy); r.Error != "" {
		t.Fatal(r.Error)
	}
	if h := m.History(); len(h) != 1 || h[0].Target != "b" {
		t.Fatalf("bounded history: %+v", h)
	}
	m.Close()
	if _, err := m.Capture(context.Background(), "b", Incident); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed: %v", err)
	}
}

func TestLookupTimeoutAndOutputLimit(t *testing.T) {
	c := config(fixture(t, `i=0; while [ "$i" -lt 70000 ]; do printf x; i=$((i+1)); done`))
	c.Targets["a"] = "example.test"
	c.DNSTimeout = 20 * time.Millisecond
	c.Resolver = resolverFunc(func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	m, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	if r := capture(t, m, context.Background(), "a", Incident); r.Error != "lookup failed or cancelled" {
		t.Fatalf("lookup timeout: %+v", r)
	}
	m.Close()
	c.Targets["a"] = "192.0.2.1"
	m, err = New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if r := capture(t, m, context.Background(), "a", Incident); r.Error != "traceroute output exceeded limit" {
		t.Fatalf("output limit: %+v", r)
	}
}

func TestFailedCaptureDoesNotReplaceHealthyBaseline(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "calls")
	exe := fixture(t, `echo call >> "`+marker+`"
if [ "$(wc -l < "`+marker+`")" -eq 2 ]; then
  echo sensitive-subprocess-detail >&2
  exit 1
fi
printf '1 192.0.2.10 1 ms\n'`)
	c := config(exe)
	m, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if r := capture(t, m, context.Background(), "a", Healthy); r.Error != "" {
		t.Fatal(r.Error)
	}
	if r := capture(t, m, context.Background(), "a", Healthy); r.Error != "traceroute failed" {
		t.Fatalf("failed capture: %+v", r)
	}
	r := capture(t, m, context.Background(), "a", Incident)
	if r.Error != "" || len(r.Comparison) != 1 || r.Comparison[0].Status != "same" {
		t.Fatalf("baseline lost: %+v", r)
	}
	if strings.Contains(m.History()[1].Error, "sensitive") {
		t.Fatal("subprocess output leaked to history")
	}
}

func TestRejectInvalidConfigurationAndRequests(t *testing.T) {
	c := config(fixture(t, `exit 1`))
	for _, change := range []func(*Config){
		func(c *Config) { c.Executable = "traceroute" },
		func(c *Config) { c.Targets["a"] = "-x" },
		func(c *Config) { c.Hops = maxHops + 1 },
		func(c *Config) { c.History = maxHistory + 1 },
		func(c *Config) { c.Concurrent = 0 },
		func(c *Config) { c.Timeout = time.Hour },
	} {
		candidate := config(c.Executable)
		change(&candidate)
		if _, err := New(candidate); err == nil {
			t.Fatalf("accepted invalid config: %+v", candidate)
		}
	}
	m, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if _, err := m.Capture(context.Background(), "missing", Healthy); !errors.Is(err, ErrTarget) {
		t.Fatal(err)
	}
	if _, err := m.Capture(context.Background(), "a", "invalid"); !errors.Is(err, ErrKind) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Capture(ctx, "a", Incident); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if len(m.History()) != 0 {
		t.Fatal("rejected requests started work")
	}
}
