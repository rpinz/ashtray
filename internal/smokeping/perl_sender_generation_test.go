package smokeping

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
)

func TestPerlSenderGenerationAndSpool(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	config := slaveFixture(t, server.URL)
	sender, err := NewSlaveOutput(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("mixed-backlog", func(t *testing.T) {
		var fail atomic.Bool
		fail.Store(true)
		deliveries := make(chan string, 3)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			if fail.Load() {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			deliveries <- r.FormValue("data")
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprintln(w, "OK")
		}))
		defer server.Close()
		config := slaveFixture(t, server.URL)
		config.Targets["second"] = SlaveTarget{Path: "site/second", Host: "second.example", Pings: 2}
		output, err := NewSlaveOutput(context.Background(), config)
		if err != nil {
			t.Fatal(err)
		}
		first := PerlSenderConfiguration{Generation: 100, Assignments: []SenderAssignment{
			{Path: "site/router", Pings: 3, Config: &SenderProbeConfig{Host: "example.com", Probe: "FPing", Step: 30}},
			{Path: "site/second", Pings: 2, Config: &SenderProbeConfig{Host: "second.example", Probe: "DNS", Step: 30}},
		}}
		if err := output.AcceptPerlSenderConfig(first); err != nil {
			t.Fatal(err)
		}
		secondSample := message.Message{Type: "fping", Source: "second", TS: 1700000001, Data: []map[string]any{
			{"host": "second.example", "cnt": 2, "loss": 0.0, "data": []float64{5, 6}},
		}}
		for _, sample := range []message.Message{slaveSample(1700000000), secondSample, slaveSample(1700000002)} {
			if err := output.Emit(sample); err != nil {
				t.Fatal(err)
			}
		}
		original := append([]slaveRecord(nil), output.spool.Records...)
		for name, targets := range map[string]map[string]SlaveTarget{
			"removed": {"source": config.Targets["source"]},
			"changed": {"source": config.Targets["source"], "second": {Path: "site/second", Host: "other.example", Pings: 2}},
		} {
			t.Run(name, func(t *testing.T) {
				replacement := config
				replacement.Targets = targets
				if _, err := NewSlaveOutput(context.Background(), replacement); err == nil {
					t.Fatal("accepted replacement incompatible with mixed backlog")
				}
				retained, err := NewSlaveOutput(context.Background(), config)
				if err != nil || retained.spool.PerlConfigGeneration != 100 || !reflect.DeepEqual(retained.spool.Records, original) {
					t.Fatalf("rejected replacement changed the retained backlog: %+v, %v", retained, err)
				}
			})
		}
		expanded := config
		expanded.Targets = map[string]SlaveTarget{
			"source": config.Targets["source"], "second": config.Targets["second"],
			"third": {Path: "site/third", Host: "third.example", Pings: 1},
		}
		replacement, err := NewSlaveOutput(context.Background(), expanded)
		if err != nil {
			t.Fatal(err)
		}
		next := first
		next.Generation++
		next.Assignments = append(append([]SenderAssignment(nil), first.Assignments...),
			SenderAssignment{Path: "site/third", Pings: 1, Config: &SenderProbeConfig{Host: "third.example", Probe: "DNS", Step: 30}})
		updatedSettings := *next.Assignments[0].Config
		updatedSettings.Offset = "50%"
		updatedSettings.Step = 60
		next.Assignments[0].Config = &updatedSettings
		if err := replacement.AcceptPerlSenderConfig(next); err != nil || !reflect.DeepEqual(replacement.spool.Records, original) {
			t.Fatalf("compatible generation changed the backlog: %v", err)
		}
		fail.Store(false)
		if err := replacement.flush(); err != nil {
			t.Fatal(err)
		}
		var delivered []string
	drain:
		for {
			select {
			case data := <-deliveries:
				delivered = append(delivered, data)
			default:
				break drain
			}
		}
		if len(replacement.spool.Records) != 0 || len(delivered) != 3 ||
			!strings.HasPrefix(delivered[0], "/site/router\t1700000000\t") ||
			!strings.HasPrefix(delivered[1], "/site/second\t1700000001\t") ||
			!strings.HasPrefix(delivered[2], "/site/router\t1700000002\t") {
			t.Fatalf("mixed backlog not delivered once in order: %q", delivered)
		}
		removed := expanded
		removed.Targets = map[string]SlaveTarget{"source": expanded.Targets["source"], "third": expanded.Targets["third"]}
		finalOutput, err := NewSlaveOutput(context.Background(), removed)
		if err != nil {
			t.Fatalf("drained target could not be removed: %v", err)
		}
		final := PerlSenderConfiguration{Generation: 102, Assignments: []SenderAssignment{next.Assignments[0], next.Assignments[2]}}
		if err := finalOutput.AcceptPerlSenderConfig(final); err != nil {
			t.Fatalf("could not accept removal after backlog drained: %v", err)
		}
	})
	if err := sender.Emit(slaveSample(1700000000)); err != nil {
		t.Fatal(err)
	}
	remote := PerlSenderConfiguration{Generation: 100, Assignments: []SenderAssignment{{
		Path: "site/router", Pings: 3, Config: &SenderProbeConfig{Host: "example.com", Probe: "FPing", Step: 30},
	}}}
	if err := sender.AcceptPerlSenderConfig(remote); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewSlaveOutput(context.Background(), config)
	if err != nil || len(restarted.spool.Records) != 1 || restarted.spool.PerlConfigGeneration != 100 {
		t.Fatalf("lost queued result or generation on restart: %v", err)
	}
	if err := restarted.AcceptPerlSenderConfig(remote); err != nil {
		t.Fatalf("rejected identical generation: %v", err)
	}
	older := remote
	older.Generation--
	if err := restarted.AcceptPerlSenderConfig(older); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("accepted stale generation: %v", err)
	}
	conflict := remote
	conflict.Assignments = append([]SenderAssignment(nil), remote.Assignments...)
	settings := *remote.Assignments[0].Config
	settings.Step++
	conflict.Assignments[0].Config = &settings
	if err := restarted.AcceptPerlSenderConfig(conflict); err == nil || !strings.Contains(err.Error(), "conflicting") {
		t.Fatalf("accepted conflicting generation: %v", err)
	}
	for name, target := range map[string]SlaveTarget{
		"host":  {Path: "site/router", Host: "other.example", Pings: 3},
		"pings": {Path: "site/router", Host: "example.com", Pings: 4},
		"path":  {Path: "site/other", Host: "example.com", Pings: 3},
	} {
		t.Run(name, func(t *testing.T) {
			changed := config
			changed.Targets = map[string]SlaveTarget{"source": target}
			if _, err := NewSlaveOutput(context.Background(), changed); err == nil {
				t.Fatal("accepted a changed target contract with a pending sample")
			}
		})
	}
	newer := remote
	newer.Generation++
	if err := restarted.AcceptPerlSenderConfig(newer); err != nil {
		t.Fatal(err)
	}
	restarted, err = NewSlaveOutput(context.Background(), config)
	if err != nil || restarted.spool.PerlConfigGeneration != 101 || len(restarted.spool.Records) != 1 {
		t.Fatalf("lost newer generation or queued result: %v", err)
	}
}
