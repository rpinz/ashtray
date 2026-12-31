package app

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/incidenttrace"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestIncidentDroppedAdmissionReasons(t *testing.T) {
	dir := t.TempDir()
	started, release, exe := filepath.Join(dir, "started"), filepath.Join(dir, "release"), filepath.Join(dir, "trace")
	script := "#!/bin/sh\necho started > '" + started + "'\nwhile [ ! -f '" + release + "' ]; do sleep 0.02; done\nprintf '1 192.0.2.1 1 ms\\n'\n"
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	m, err := incidenttrace.New(incidenttrace.Config{Executable: exe,
		Targets: map[string]string{"a": "192.0.2.1", "b": "192.0.2.2"},
		Timeout: 4 * time.Second, DNSTimeout: time.Second, Cooldown: time.Minute,
		Concurrent: 1, History: 4, Hops: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	var genA, genB atomic.Uint64
	genA.Store(1)
	genB.Store(1)
	logs := make(chan string, 20)
	d := &incidentDiagnostics{manager: m, events: make(chan smokeping.IncidentTransition, 16),
		generations: map[string]*atomic.Uint64{"a": &genA, "b": &genB},
		logDrop:     func(reason string) { logs <- reason }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	d.events <- smokeping.IncidentTransition{Target: "a", Active: true, Generation: 1}
	waitIncident(t, func() bool { _, err := os.Stat(started); return err == nil })
	d.events <- smokeping.IncidentTransition{Target: "b", Active: true, Generation: 1}
	expect := func(want string) {
		t.Helper()
		select {
		case got := <-logs:
			if got != want {
				t.Fatalf("drop reason %q, want %q", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("missing drop reason %q", want)
		}
	}
	expect("busy")
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitIncident(t, func() bool { return len(m.History()) == 1 })
	d.events <- smokeping.IncidentTransition{Target: "a", Active: false, Generation: 1}
	expect("cooldown")
	genA.Store(2)
	d.events <- smokeping.IncidentTransition{Target: "a", Active: true, Generation: 1}
	expect("superseded")
	d.queueDrops.Add(1)
	expect("queue full")
	d.events <- smokeping.IncidentTransition{Target: "a", Active: false, Generation: 2}
	select {
	case got := <-logs:
		t.Fatalf("cooldown log was not rate-limited: %s", got)
	case <-time.After(100 * time.Millisecond):
	}
}
