package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/publicstatus"
	"github.com/rpinz/ashtray/internal/web"
)

func TestPublicStatusCheckpointFailureDoesNotBlockObservations(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}

	warning, critical := 5.0, 50.0
	selection := publicStatusSelection{source: "source", path: "site/a", host: "host", config: publicstatus.Config{
		Alias: "Public", Source: "source", Target: "host", Sender: "local",
		Loss: publicstatus.Thresholds{Warning: &warning, Critical: &critical}, MaxAge: time.Minute,
		EntryConfirmations: 1, RecoveryConfirmations: 1,
	}}
	cfg := Config{RuntimeDir: dir}
	runtime := newPublicStatusRuntime(cfg, []publicStatusSelection{selection})
	if runtime.streams[0].disabled.Load() {
		t.Fatal("checkpoint was not opened")
	}
	defer func() {
		if err := runtime.close(); err != nil {
			t.Error(err)
		}
	}()
	send := func() {
		t.Helper()
		time.Sleep(time.Millisecond)
		runtime.observe("source", "", message.Message{Type: "fping", TS: float64(time.Now().UnixNano()) / 1e9,
			Data: []map[string]any{{"host": "host", "loss": 0.0, "median": 2.0}}})
	}
	wait := func(condition func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !condition() {
			if time.Now().After(deadline) {
				t.Fatal("status update timeout")
			}
			time.Sleep(time.Millisecond)
		}
	}
	send()
	wait(func() bool { return runtime.streams[0].statusAt(time.Now()) == "healthy" })
	runtime.markUnknown("source", "")
	if got := runtime.streams[0].statusAt(time.Now()); got != "unknown" {
		t.Fatalf("missed write exposed %q", got)
	}
	wait(func() bool { return runtime.streams[0].applied.Load() == runtime.streams[0].generation.Load() })
	send()
	wait(func() bool { return runtime.streams[0].statusAt(time.Now()) == "healthy" })
	path, err := publicstatus.StatePath(dir, selection.config)
	if err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Dir(path)
	if err := os.Chmod(stateDir, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(stateDir, 0700)
	send()
	wait(runtime.streams[0].disabled.Load)
	if got := runtime.streams[0].statusAt(time.Now()); got != "unknown" {
		t.Fatalf("checkpoint failure exposed %q", got)
	}
	// The measurement hook is best effort; a failed checkpoint cannot block
	// future probe output or be mistaken for a successful status update.
	send()
	if got := runtime.streams[0].statusAt(time.Now()); got != "unknown" {
		t.Fatalf("failed detector recovered without reconciliation: %q", got)
	}
}

func TestPublicStatusQueuedSamplesCannotReconfirmAfterInvalidation(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	warning, critical := 5.0, 50.0
	selection := publicStatusSelection{source: "source", host: "host", config: publicstatus.Config{
		Alias: "Public", Source: "source", Target: "host", Sender: "local",
		Loss: publicstatus.Thresholds{Warning: &warning, Critical: &critical}, MaxAge: time.Minute,
		EntryConfirmations: 3, RecoveryConfirmations: 3,
	}}
	if _, err := publicstatus.EnsureStateDir(dir, selection.config); err != nil {
		t.Fatal(err)
	}
	path, err := publicstatus.StatePath(dir, selection.config)
	if err != nil {
		t.Fatal(err)
	}
	detector, err := publicstatus.Open(path, selection.config, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	stream := &publicStatusStream{
		selection: selection, detector: detector, status: publicstatus.Unknown,
		queue: make(chan publicStatusEvent, 32), stop: make(chan struct{}), done: make(chan struct{}),
	}
	runtime := &publicStatusRuntime{streams: []*publicStatusStream{stream}, byKey: map[publicStatusKey]*publicStatusStream{
		{source: "source"}: stream,
	}}
	loss := 0.0
	sample := func(stamp time.Time) publicstatus.Sample {
		return publicstatus.Sample{Source: "source", Target: "host", Sender: "local", Time: stamp, LossPercent: &loss}
	}
	time.Sleep(time.Millisecond)
	old := time.Now()
	stream.queue <- publicStatusEvent{sample: sample(old), generation: 0}
	runtime.markUnknown("source", "")
	// Exercise both a delayed old-generation event and an event stamped with
	// the new generation but carrying a pre-invalidation measurement.
	stream.queue <- publicStatusEvent{sample: sample(old.Add(time.Nanosecond)), generation: 0}
	stream.queue <- publicStatusEvent{sample: sample(old.Add(2 * time.Nanosecond)), generation: 1}
	go stream.run()
	defer func() {
		if err := runtime.close(); err != nil {
			t.Error(err)
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for stream.applied.Load() != 1 {
		if time.Now().After(deadline) {
			t.Fatal("invalidation was not applied")
		}
		time.Sleep(time.Millisecond)
	}
	for i := 0; i < 2; i++ {
		time.Sleep(time.Millisecond)
		stamp := time.Now()
		stream.queue <- publicStatusEvent{sample: sample(stamp), generation: 1}
		for {
			stream.mu.RLock()
			last := stream.last
			stream.mu.RUnlock()
			if last.Equal(stamp) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("new observation was not processed")
			}
			time.Sleep(time.Millisecond)
		}
	}
	if got := stream.statusAt(time.Now()); got != "unknown" {
		t.Fatalf("pre-invalidation observations counted toward recovery: %s", got)
	}
}

func TestPublicStatusMaintenanceOverlayPreservesDetector(t *testing.T) {
	now := time.Now().UTC()
	cfg := maintenancePauseFixture()
	schedule := fmt.Sprintf(`{"enabled":true,"windows":[{"id":"private-window","start":%q,"end":%q,"targets":["site/a"],"action":"pause-measurements"}]}`,
		now.Add(-time.Minute).Format(time.RFC3339), now.Add(time.Minute).Format(time.RFC3339))
	pause, err := DecodeLocalMaintenancePause(strings.NewReader(schedule), cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	stream := &publicStatusStream{
		selection: publicStatusSelection{source: smokeSourceID("site/a"), path: "site/a", host: "192.0.2.1",
			config: publicstatus.Config{Alias: "Public", MaxAge: time.Minute}},
		status: publicstatus.Healthy, last: now, updated: now,
	}
	runtime := &publicStatusRuntime{streams: []*publicStatusStream{stream}}
	dashboard, err := web.NewDashboard(5)
	if err != nil {
		t.Fatal(err)
	}
	page, err := runtime.snapshot(context.Background(), dashboard, pause)
	if err != nil || len(page.Targets) != 1 || page.Targets[0].Status != "maintenance" ||
		strings.Contains(page.Targets[0].MaintenanceNotice, "private-window") {
		t.Fatalf("unexpected maintenance page: %+v %v", page, err)
	}
	summary := runtime.statusSnapshot(pause, now)
	if len(summary.Targets) != 1 || summary.Targets[0].Alias != "Public" || summary.Targets[0].Status != "maintenance" {
		t.Fatalf("unexpected summary maintenance overlay: %+v", summary)
	}
	summary = runtime.statusSnapshot(pause, now.Add(2*time.Minute))
	if summary.Targets[0].Status != "unknown" {
		t.Fatalf("stale summary after maintenance: %+v", summary)
	}
	if got := stream.statusAt(now.Add(2 * time.Minute)); got != "unknown" {
		t.Fatalf("expired stale measurement became %q", got)
	}
	if stream.status != publicstatus.Healthy {
		t.Fatal("maintenance overwrote underlying detector state")
	}
}
