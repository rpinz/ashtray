package publicstatus

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func number(n float64) *float64 { return &n }

func config() Config {
	return Config{Alias: "Public service", Source: "private-source", Target: "private-target",
		Sender: "private-sender", Loss: Thresholds{number(10), number(30)}, MaxAge: time.Minute}
}

func testDir(t *testing.T) string {
	t.Helper()
	name, err := os.MkdirTemp(".", ".status-test-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(name) })
	path, err := filepath.Abs(name)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// The checkout's ancestor can be world-writable without the sticky bit.
// Exercise the store with a pre-opened private test directory, while leaving
// the production ancestry checks intact.
func testOpen(path string, cfg Config, now time.Time) (*Detector, error) {
	return open(path, cfg, now, func(path string, cfg Config) (*store, detectorState, error) {
		return openStoreWithDirectory(path, cfg, func(dir string) (int, error) {
			return unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		})
	})
}

func mustOpen(t *testing.T, path string, cfg Config, now time.Time) *Detector {
	t.Helper()
	d, err := testOpen(path, cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func observe(t *testing.T, d *Detector, tm time.Time, loss, latency *float64) {
	t.Helper()
	accepted, err := d.Observe(Sample{Source: "private-source", Target: "private-target", Sender: "private-sender",
		Time: tm, LossPercent: loss, LatencyMillis: latency}, tm)
	if err != nil || !accepted {
		t.Fatalf("observe: accepted=%v err=%v", accepted, err)
	}
}

func wantStatus(t *testing.T, d *Detector, now time.Time, want Status) {
	t.Helper()
	if got := d.Snapshot(now).Status; got != want {
		t.Fatalf("status = %s, want %s", got, want)
	}
}

func TestConfigValidation(t *testing.T) {
	cfg := config()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := []func(*Config){
		func(c *Config) { c.Alias = "" },
		func(c *Config) { c.Source = "" },
		func(c *Config) { c.Target = "" },
		func(c *Config) { c.Sender = "" },
		func(c *Config) { c.StreamBinding = strings.Repeat("a", 63) },
		func(c *Config) { c.StreamBinding = strings.Repeat("A", 64) },
		func(c *Config) { c.StreamBinding = strings.Repeat("g", 64) },
		func(c *Config) { c.Loss.Warning = nil },
		func(c *Config) { c.Loss.Warning = number(math.NaN()) },
		func(c *Config) { c.Loss.Critical = number(101) },
		func(c *Config) { c.Loss.Warning = c.Loss.Critical },
		func(c *Config) { c.Latency = &Thresholds{number(1), nil} },
		func(c *Config) { c.MaxAge = 0 },
		func(c *Config) { c.MaxAge = MaxAgeLimit + time.Nanosecond },
		func(c *Config) { c.EntryConfirmations = MaxConfirmations + 1 },
		func(c *Config) { c.RecoveryConfirmations = -1 },
	}
	for i, change := range cases {
		c := config()
		change(&c)
		if c.Validate() == nil {
			t.Errorf("case %d accepted", i)
		}
	}
	if ValidateConfigs([]Config{cfg, cfg}) == nil {
		t.Fatal("duplicate accepted")
	}
	cfg.MaxAge = MaxAgeLimit
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestStatePath(t *testing.T) {
	cfg := config()
	path, err := StatePath("/var/lib/ashtray", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "state.json" || filepath.Dir(filepath.Dir(path)) != "/var/lib/ashtray/"+DirectoryName {
		t.Fatal(path)
	}
	changed := config()
	changed.Alias = "other"
	changed.StreamBinding = strings.Repeat("a", 64)
	same, err := StatePath("/var/lib/ashtray", changed)
	if err != nil || same != path {
		t.Fatal(same, err)
	}

	changed.Sender = "another sender"
	other, err := StatePath("/var/lib/ashtray", changed)
	if err != nil || other == path {
		t.Fatal(other, err)
	}
	if _, err := StatePath("relative", cfg); err == nil {
		t.Fatal("relative runtime directory accepted")
	}
}

func TestStreamBindingRejectsChangedProbeConfig(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cfg := config()
	cfg.StreamBinding = strings.Repeat("a", 64)
	path := filepath.Join(testDir(t), "state")
	d := mustOpen(t, path, cfg, now)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), cfg.StreamBinding) {
		t.Fatal("raw stream binding in checkpoint")
	}
	_ = d.Close()
	changed := cfg
	changed.StreamBinding = strings.Repeat("b", 64)
	if _, err := testOpen(path, changed, now); err == nil {
		t.Fatal("changed stream binding accepted")
	}
	d = mustOpen(t, path, cfg, now)
	wantStatus(t, d, now, Unknown)
}

func TestDetectorTransitionsFreshnessAndPrivacy(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cfg := config()
	cfg.Latency = &Thresholds{number(100), number(200)}
	d := mustOpen(t, filepath.Join(testDir(t), "state"), cfg, now)
	// Mutating the caller's thresholds must not affect the detector.
	*cfg.Loss.Warning = 99
	for i := 1; i <= 3; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		observe(t, d, at, number(0), number(20))
		if i < 3 {
			wantStatus(t, d, at, Unknown)
		}
	}
	wantStatus(t, d, now.Add(3*time.Second), Healthy)
	for i := 4; i <= 6; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		observe(t, d, at, number(10), number(20))
		if i < 6 {
			wantStatus(t, d, at, Healthy)
		}
	}
	wantStatus(t, d, now.Add(6*time.Second), Warning)
	for i := 7; i <= 9; i++ {
		observe(t, d, now.Add(time.Duration(i)*time.Second), number(0), number(200))
	}
	wantStatus(t, d, now.Add(9*time.Second), Critical)
	for i := 10; i <= 12; i++ {
		observe(t, d, now.Add(time.Duration(i)*time.Second), number(0), number(20))
		if i < 12 {
			wantStatus(t, d, now.Add(time.Duration(i)*time.Second), Critical)
		}
	}
	wantStatus(t, d, now.Add(12*time.Second), Healthy)
	observe(t, d, now.Add(13*time.Second), number(0), nil)
	wantStatus(t, d, now.Add(13*time.Second), Unknown)
	for i := 14; i <= 16; i++ {
		observe(t, d, now.Add(time.Duration(i)*time.Second), number(0), number(20))
	}
	wantStatus(t, d, now.Add(16*time.Second), Healthy)
	wantStatus(t, d, now.Add(77*time.Second), Unknown)
	observe(t, d, now.Add(78*time.Second), number(0), number(20))
	wantStatus(t, d, now.Add(78*time.Second), Unknown)
	b, _ := json.Marshal(d.Snapshot(now.Add(78 * time.Second)))
	if strings.Contains(string(b), "private-") {
		t.Fatalf("private identity leaked: %s", b)
	}
}

func TestObservationCursor(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	d := mustOpen(t, filepath.Join(testDir(t), "state"), config(), now)
	s := Sample{Source: "private-source", Target: "private-target", Sender: "private-sender", LossPercent: number(0), Time: now.Add(time.Second)}
	if accepted, err := d.Observe(s, s.Time); !accepted || err != nil {
		t.Fatal(accepted, err)
	}
	for i := 0; i < 5; i++ {
		if accepted, err := d.Observe(s, s.Time); accepted || err != nil {
			t.Fatal("replay", accepted, err)
		}
		wantStatus(t, d, s.Time, Unknown)
	}
	bad := s
	bad.Sender = "other"
	if _, err := d.Observe(bad, s.Time); err == nil {
		t.Fatal("wrong sender accepted")
	}
	bad = s
	bad.Time = now.Add(2 * time.Second)
	if _, err := d.Observe(bad, now); err == nil {
		t.Fatal("future sample accepted")
	}
	bad.Time = now.Add(3 * time.Second)
	if _, err := d.Observe(bad, now.Add(2*time.Minute)); err == nil {
		t.Fatal("stale sample accepted")
	}
	observe(t, d, now.Add(2*time.Second), number(0), nil)
	observe(t, d, now.Add(3*time.Second), number(0), nil)
	wantStatus(t, d, now.Add(3*time.Second), Healthy)
}

func TestPersistenceFailureAndRestart(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(testDir(t), "state")
	d := mustOpen(t, path, config(), now)
	for i := 1; i <= 3; i++ {
		observe(t, d, now.Add(time.Duration(i)*time.Second), number(0), nil)
	}
	if _, err := testOpen(path, config(), now); err == nil {
		t.Fatal("second owner accepted")
	}
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	at := now.Add(4 * time.Second)
	_, err := d.Observe(Sample{Source: "private-source", Target: "private-target", Sender: "private-sender", Time: at, LossPercent: number(99)}, at)
	if err == nil {
		t.Fatal("expected write failure")
	}
	wantStatus(t, d, at, Unknown)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	d = mustOpen(t, path, config(), at)
	wantStatus(t, d, at, Unknown)
	// Replaying the failed observation and reading the page cannot restore health.
	s := Sample{Source: "private-source", Target: "private-target", Sender: "private-sender", Time: at, LossPercent: number(99)}
	if accepted, err := d.Observe(s, at); accepted || err != nil {
		t.Fatal(accepted, err)
	}
	for i := 5; i <= 7; i++ {
		observe(t, d, now.Add(time.Duration(i)*time.Second), number(99), nil)
		if i < 7 {
			wantStatus(t, d, now.Add(time.Duration(i)*time.Second), Unknown)
		}
	}
	wantStatus(t, d, now.Add(7*time.Second), Critical)
	_ = d.Close()
	changed := config()
	changed.Sender = "different"
	if _, err := testOpen(path, changed, now.Add(8*time.Second)); err == nil {
		t.Fatal("changed identity accepted")
	}
}

func TestCheckpointProtection(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(testDir(t), "state")
	d := mustOpen(t, path, config(), now)
	for _, file := range []string{path, filepath.Join(filepath.Dir(path), lockName)} {
		info, err := os.Stat(file)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatalf("private file %s: %v %v", file, info, err)
		}

	}
	_ = d.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := testOpen(path, config(), now); err == nil {
		t.Fatal("missing checkpoint accepted")
	}
}

func TestReplacedLockCannotAcquireCheckpoint(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(testDir(t), "state")
	d := mustOpen(t, path, config(), now)
	if err := os.Remove(filepath.Join(filepath.Dir(path), lockName)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := testOpen(path, config(), now); err == nil {
			t.Fatal("replaced lock accepted")
		}
	}
	_ = d.Close()
	if _, err := testOpen(path, config(), now); err == nil {
		t.Fatal("replaced lock accepted after close")
	}
}

func TestRestartRetainsSeverityAndRequiresRecovery(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(testDir(t), "state")
	cfg := config()
	cfg.EntryConfirmations, cfg.RecoveryConfirmations = 2, 4
	d := mustOpen(t, path, cfg, now)
	for i := 1; i <= 2; i++ {
		observe(t, d, now.Add(time.Duration(i)*time.Second), number(90), nil)
	}
	wantStatus(t, d, now.Add(2*time.Second), Critical)
	_ = d.Close()
	d = mustOpen(t, path, cfg, now.Add(3*time.Second))
	for i := 4; i <= 7; i++ {
		at := now.Add(time.Duration(i) * time.Second)
		observe(t, d, at, number(10), nil)
		if i < 7 {
			wantStatus(t, d, at, Unknown)
		}
	}
	wantStatus(t, d, now.Add(7*time.Second), Warning)
}

func TestRestartClockRollbackDoesNotAcceptOldSamples(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	path := filepath.Join(testDir(t), "state")
	d := mustOpen(t, path, config(), now)
	s := Sample{Source: "private-source", Target: "private-target", Sender: "private-sender",
		Time: now.Add(time.Second), LossPercent: number(0)}
	if accepted, err := d.Observe(s, now.Add(10*time.Second)); !accepted || err != nil {
		t.Fatal(accepted, err)
	}
	_ = d.Close()
	d = mustOpen(t, path, config(), now.Add(5*time.Second))
	s.Time = now.Add(8 * time.Second)
	if accepted, err := d.Observe(s, now.Add(11*time.Second)); accepted || err != nil {
		t.Fatal("accepted sample from before last durable observation time", accepted, err)
	}
	wantStatus(t, d, now.Add(11*time.Second), Unknown)
}

func TestSymlinkCheckpointRejected(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dir := testDir(t)
	path := filepath.Join(dir, "state")
	d := mustOpen(t, path, config(), now)
	_ = d.Close()
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	if _, err := testOpen(path, config(), now); err == nil {
		t.Fatal("symlink checkpoint accepted")
	}
}

func TestLossCriticalWithMissingLatency(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cfg := config()
	cfg.Latency = &Thresholds{number(100), number(200)}
	d := mustOpen(t, filepath.Join(testDir(t), "state"), cfg, now)
	for i := 1; i <= 3; i++ {
		observe(t, d, now.Add(time.Duration(i)*time.Second), number(30), nil)
	}
	wantStatus(t, d, now.Add(3*time.Second), Critical)
	observe(t, d, now.Add(4*time.Second), number(10), nil)
	wantStatus(t, d, now.Add(4*time.Second), Unknown)
	observe(t, d, now.Add(5*time.Second), nil, number(200))
	wantStatus(t, d, now.Add(5*time.Second), Unknown)
	observe(t, d, now.Add(6*time.Second), number(100), number(math.NaN()))
	wantStatus(t, d, now.Add(6*time.Second), Unknown)
	observe(t, d, now.Add(7*time.Second), number(100), nil)
	observe(t, d, now.Add(8*time.Second), number(100), nil)
	wantStatus(t, d, now.Add(8*time.Second), Critical)
}

func TestStaleBoundary(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cfg := config()
	cfg.EntryConfirmations, cfg.RecoveryConfirmations = 1, 1
	d := mustOpen(t, filepath.Join(testDir(t), "state"), cfg, now)
	observe(t, d, now.Add(time.Second), number(0), nil)
	wantStatus(t, d, now.Add(time.Second+cfg.MaxAge-time.Nanosecond), Healthy)
	wantStatus(t, d, now.Add(time.Second+cfg.MaxAge), Unknown)
	s := Sample{Source: cfg.Source, Target: cfg.Target, Sender: cfg.Sender,
		Time: now.Add(2 * time.Second), LossPercent: number(0)}
	if accepted, err := d.Observe(s, s.Time.Add(cfg.MaxAge)); accepted || err == nil {
		t.Fatal("sample at freshness boundary accepted", accepted, err)
	}

	cfg.EntryConfirmations = 2
	d = mustOpen(t, filepath.Join(testDir(t), "state"), cfg, now)
	observe(t, d, now.Add(time.Second), number(90), nil)
	at := now.Add(time.Second + cfg.MaxAge)
	observe(t, d, at, number(90), nil)
	wantStatus(t, d, at, Unknown)
	observe(t, d, at.Add(time.Second), number(90), nil)
	wantStatus(t, d, at.Add(time.Second), Critical)
}
