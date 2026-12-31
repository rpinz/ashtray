package incidenttrace

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestHealthyCaptureSupersededDoesNotBecomeBaseline(t *testing.T) {
	dir := t.TempDir()
	started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	exe := fixture(t, `echo started > "`+started+`"
while [ ! -f "`+release+`" ]; do sleep 0.01; done
printf '1 192.0.2.3 1 ms\n'`)
	m, err := New(config(exe))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	var generation atomic.Uint64
	generation.Store(1)
	ch, err := m.CaptureHealthyIfCurrent(context.Background(), "a", &generation, 1)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("trace did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	generation.Store(2)
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-ch:
		if r.Error != "capture superseded by newer alert transition" {
			t.Fatalf("superseded capture: %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("trace did not finish")
	}
	r := capture(t, m, context.Background(), "a", Incident)
	if r.Error != "" || len(r.Comparison) != 0 {
		t.Fatalf("superseded healthy path became baseline: %+v", r)
	}
}
