package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

type outputReadiness struct {
	State       string     `json:"state"`
	LastAttempt *time.Time `json:"last_attempt,omitempty"`
	LastSuccess *time.Time `json:"last_success,omitempty"`
	LastFailure *time.Time `json:"last_failure,omitempty"`
}

type receiverReadiness struct {
	State  string `json:"state"`
	Reason string `json:"reason"`
}

type componentReadiness struct {
	State  string `json:"state"`
	Reason string `json:"reason"`
}

type readinessSnapshot struct {
	Status    string                                `json:"status"`
	Scope     string                                `json:"scope"`
	Outputs   map[string]map[string]outputReadiness `json:"outputs"`
	Checks    map[string]componentReadiness         `json:"checks"`
	Receivers map[string]receiverReadiness          `json:"receivers"`
}

type readinessTracker struct {
	mu        sync.RWMutex
	status    string
	outputs   map[string]map[string]outputReadiness
	checks    map[string]componentReadiness
	receivers map[string]receiverReadiness
}

func newReadinessTracker() *readinessTracker {
	return &readinessTracker{status: "starting"}
}

func (t *readinessTracker) setStatus(status string) {
	t.mu.Lock()
	t.status = status
	t.mu.Unlock()
}

func (t *readinessTracker) configure(outputRoutes map[string][]string, checks map[string]componentReadiness, receivers map[string]string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.outputs = make(map[string]map[string]outputReadiness, len(outputRoutes))
	for probe, names := range outputRoutes {
		t.outputs[probe] = make(map[string]outputReadiness, len(names))
		for _, name := range names {
			t.outputs[probe][name] = outputReadiness{State: "unknown"}
		}
	}
	t.checks = make(map[string]componentReadiness, len(checks))
	for name, check := range checks {
		t.checks[name] = check
	}
	t.receivers = make(map[string]receiverReadiness, len(receivers))
	for name, reason := range receivers {
		t.receivers[name] = receiverReadiness{State: "unknown", Reason: reason}
	}
}

func (t *readinessTracker) observeOutput(probe, name string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.outputs[probe][name]
	now := time.Now().UTC()
	state.LastAttempt = &now
	if err != nil {
		state.State = "error"
		state.LastFailure = &now
	} else {
		state.State = "ok"
		state.LastSuccess = &now
	}
	t.outputs[probe][name] = state
}

func (t *readinessTracker) observeCheck(name string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.checks[name]; !ok {
		return
	}
	if err != nil {
		t.checks[name] = componentReadiness{State: "error", Reason: "Most recent receiver persistence attempt failed."}
	} else {
		t.checks[name] = componentReadiness{State: "ok", Reason: "Most recent receiver persistence attempt succeeded."}
	}
}

func (t *readinessTracker) snapshot() readinessSnapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()
	outputs := make(map[string]map[string]outputReadiness, len(t.outputs))
	degraded, unknown := false, false
	for probe, routes := range t.outputs {
		outputs[probe] = make(map[string]outputReadiness, len(routes))
		for name, state := range routes {
			outputs[probe][name] = state
			switch state.State {
			case "error":
				degraded = true
			case "unknown":
				unknown = true
			}
		}
	}
	status := t.status
	checks := make(map[string]componentReadiness, len(t.checks))
	for name, check := range t.checks {
		checks[name] = check
		switch check.State {
		case "error":
			degraded = true
		case "unknown":
			unknown = true
		}
	}
	if status == "ready" {
		switch {
		case degraded:
			status = "degraded"
		case unknown:
			status = "unknown"
		}
	}
	receivers := make(map[string]receiverReadiness, len(t.receivers))
	for name, state := range t.receivers {
		receivers[name] = state
	}
	return readinessSnapshot{
		Status:  status,
		Scope:   "Runtime lifecycle, observed probe-output emissions and receiver persistence attempts; sender delivery is not implied.",
		Outputs: outputs, Checks: checks, Receivers: receivers,
	}
}

func (t *readinessTracker) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		snapshot := t.snapshot()
		status := http.StatusOK
		if snapshot.Status != "ready" {
			status = http.StatusServiceUnavailable
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if r.Method == http.MethodHead {
			return
		}
		_ = json.NewEncoder(w).Encode(snapshot)
	})
}

func configuredReceiverReadiness(zmqConnect map[string]bool, smokeSlave bool) map[string]string {
	receivers := make(map[string]string)
	for name, connected := range zmqConnect {
		if connected {
			receivers[name] = "ZeroMQ PUB send success does not confirm receiver delivery."
		}
	}
	if smokeSlave {
		receivers["smoke_slave"] = "Emit success confirms local spooling; receiver delivery may be queued for retry."
	}
	return receivers
}

func emitConfiguredOutputs(probe string, names []string, msg message.Message, emitters map[string]func(message.Message) error, readiness *readinessTracker) error {
	for _, name := range names {
		err := emitters[name](msg)
		readiness.observeOutput(probe, name, err)
		if err != nil {
			return fmt.Errorf("output %q: %w", name, err)
		}
	}
	return nil
}
