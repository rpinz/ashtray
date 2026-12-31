package app

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestIncidentDroppedCancellation(t *testing.T) {
	var generation atomic.Uint64
	generation.Store(1)
	logs := make(chan string, 2)
	d := &incidentDiagnostics{events: make(chan smokeping.IncidentTransition, 1),
		generations: map[string]*atomic.Uint64{"sensitive-target": &generation},
		logDrop:     func(reason string) { logs <- reason }}
	d.events <- smokeping.IncidentTransition{Target: "sensitive-target", Active: true, Generation: 1}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d.run(ctx)
	select {
	case reason := <-logs:
		if reason != "cancelled" {
			t.Fatalf("unexpected cancellation reason %q", reason)
		}
	default:
		t.Fatal("cancelled admission was not reported")
	}
}
