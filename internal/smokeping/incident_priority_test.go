package smokeping

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
)

func TestIncidentObserverPreservesPriorityAndMatcherNotifications(t *testing.T) {
	dir := t.TempDir()
	logfile, executable := filepath.Join(dir, "notifications"), filepath.Join(dir, "notify")
	script := "#!/bin/sh\nprintf '%s %s\\n' \"$1\" \"$6\" >> '" + logfile + "'\n"
	if err := os.WriteFile(executable, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	loss, err := CompilePattern("loss", ">0%")
	if err != nil {
		t.Fatal(err)
	}
	matcher, err := CompileMatcher("Avgratio(historic=>1,current=>1,comparator=>'>',percentage=>150)")
	if err != nil {
		t.Fatal(err)
	}
	run := func(enabled bool) ([]byte, []bool) {
		t.Helper()
		_ = os.Remove(logfile)
		cfg := AlertOutputConfig{
			Target: Target{Path: "router", Host: "host", Alerts: []string{"loss", "ratio"}},
			Alerts: map[string]Alert{
				"loss":  {Type: "loss", Pattern: loss, EdgeTrigger: true, Priority: 1},
				"ratio": {Type: "matcher", Matcher: matcher, EdgeTrigger: true, Priority: 2},
			},
			Recipients: []AlertRecipient{{Command: executable}},
		}
		events := make(chan IncidentTransition, 10)
		var gen atomic.Uint64
		if enabled {
			cfg.IncidentTransitions = &IncidentTransitionSink{Events: events, Generation: &gen}
		}
		alert, err := NewAlertOutput(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		for _, sample := range []struct{ loss, median float64 }{{0, 10}, {.5, 20}, {0, 10}, {0, 30}, {0, 10}} {
			if err := alert.Emit(message.Message{Type: "fping", Data: []map[string]any{
				{"host": "host", "loss": sample.loss, "median": sample.median},
			}}); err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(logfile)
		if err != nil {
			t.Fatal(err)
		}
		return data, []bool{alert.previous["loss"], alert.previous["ratio"]}
	}
	without, previousWithout := run(false)
	with, previousWith := run(true)
	if !reflect.DeepEqual(without, with) || !reflect.DeepEqual(previousWithout, previousWith) {
		t.Fatalf("observer changed alert behavior: %q %v vs %q %v", without, previousWithout, with, previousWith)
	}
}
