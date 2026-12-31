package smokeping

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
)

func TestIncidentTransitionAggregateAndNonblocking(t *testing.T) {
	loss, err := CompilePattern("loss", ">0%")
	if err != nil {
		t.Fatal(err)
	}
	rtt, err := CompilePattern("rtt", ">10")
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan IncidentTransition, 1)
	var generation atomic.Uint64
	var dropped atomic.Uint64
	cfg := AlertOutputConfig{Target: Target{Path: "local", Host: "192.0.2.1", Alerts: []string{"loss", "rtt"}},
		Alerts: map[string]Alert{
			"loss": {Type: "loss", Pattern: loss, EdgeTrigger: false},
			"rtt":  {Type: "rtt", Pattern: rtt, Priority: 1},
		}, IncidentTransitions: &IncidentTransitionSink{Events: events, Generation: &generation, Dropped: &dropped}}
	output, err := NewAlertOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := output.Emit(message.Message{Type: "fping", Data: []map[string]any{
		{"host": "different", "loss": .5, "median": 1.0},
	}}); err == nil || generation.Load() != 0 {
		t.Fatal("invalid sample changed incident state")
	}
	emit := func(loss, median float64) {
		t.Helper()
		if err := output.Emit(message.Message{Type: "fping", Data: []map[string]any{
			{"host": "192.0.2.1", "loss": loss, "median": median},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	emit(0, 1)
	if generation.Load() != 0 {
		t.Fatal("startup fabricated a healthy transition")
	}
	emit(.5, 1)
	if event := <-events; !event.Active || event.Target != "local" || event.Generation != 2 {
		t.Fatalf("raise: %+v", event)
	}
	emit(.5, 20)
	emit(0, 20)
	if generation.Load() != 4 {
		t.Fatal("aggregate cleared while another detector remained active")
	}
	emit(0, 1)
	if event := <-events; event.Active || event.Generation != 6 {
		t.Fatalf("clear: %+v", event)
	}
	events <- IncidentTransition{}
	emit(.5, 1)
	if generation.Load() != 8 || dropped.Load() != 1 {
		t.Fatal("saturated observer did not advance generation")
	}
	for _, invalid := range []AlertOutputConfig{
		{Sender: "remote", IncidentTransitions: cfg.IncidentTransitions},
		{StateFile: "/unused", IncidentTransitions: cfg.IncidentTransitions},
		{IncidentTransitions: &IncidentTransitionSink{}},
	} {
		if _, err := NewAlertOutput(context.Background(), invalid); err == nil {
			t.Fatal("accepted ineligible transition sink")
		}
	}
}
