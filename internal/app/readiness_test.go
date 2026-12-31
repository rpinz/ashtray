package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
)

func TestReadinessRequiresObservedRoutesAndRecoversPerRoute(t *testing.T) {
	tracker := newReadinessTracker()
	tracker.configure(
		map[string][]string{"target-a": {"archive"}, "target-b": {"archive"}},
		nil,
		map[string]string{"sender": "receiver delivery cannot be confirmed"},
	)
	handler := tracker.handler()
	tracker.setStatus("ready")

	assertResponse := func(wantStatus int, wantRuntime string) readinessSnapshot {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if response.Code != wantStatus {
			t.Fatalf("status code = %d, want %d; body: %s", response.Code, wantStatus, response.Body.String())
		}
		var got readinessSnapshot
		if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode readiness: %v", err)
		}
		if got.Status != wantRuntime {
			t.Errorf("runtime status = %q, want %q", got.Status, wantRuntime)
		}
		return got
	}

	got := assertResponse(http.StatusServiceUnavailable, "unknown")
	if got.Outputs["target-a"]["archive"].State != "unknown" {
		t.Errorf("unobserved route state = %q, want unknown", got.Outputs["target-a"]["archive"].State)
	}
	if got.Receivers["sender"].State != "unknown" {
		t.Errorf("receiver state = %q, want unknown", got.Receivers["sender"].State)
	}

	failure := errors.New("private output detail")
	tracker.observeOutput("target-a", "archive", failure)
	tracker.observeOutput("target-b", "archive", failure)
	failed := assertResponse(http.StatusServiceUnavailable, "degraded")
	if failed.Outputs["target-a"]["archive"].State != "error" || failed.Outputs["target-b"]["archive"].State != "error" {
		t.Errorf("route states after separate observations = %#v", failed.Outputs)
	}
	errorResponse := httptest.NewRecorder()
	handler.ServeHTTP(errorResponse, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if strings.Contains(errorResponse.Body.String(), "private output detail") {
		t.Error("readiness response exposed the output error")
	}

	tracker.observeOutput("target-b", "archive", nil)
	stillFailed := assertResponse(http.StatusServiceUnavailable, "degraded")
	if stillFailed.Outputs["target-a"]["archive"].State != "error" {
		t.Error("one target's successful emission cleared a different target's failure")
	}
	tracker.observeOutput("target-a", "archive", nil)
	recovered := assertResponse(http.StatusOK, "ready")
	if recovered.Outputs["target-a"]["archive"].LastSuccess == nil ||
		recovered.Outputs["target-a"]["archive"].LastFailure == nil {
		t.Error("recovery did not retain both success and failure timestamps")
	}
	if recovered.Receivers["sender"].State != "unknown" {
		t.Error("observing output success incorrectly resolved receiver delivery")
	}

	tracker.setStatus("stopping")
	assertResponse(http.StatusServiceUnavailable, "stopping")
}

func TestMasterPersistenceReadinessTracksEachTarget(t *testing.T) {
	tracker := newReadinessTracker()
	tracker.configure(
		map[string][]string{"probe": {"rrd"}},
		map[string]componentReadiness{
			"sender-a:target": {State: "unknown"},
			"sender-b:target": {State: "unknown"},
		},
		nil,
	)
	tracker.observeOutput("probe", "rrd", nil)
	tracker.setStatus("ready")

	snapshot := tracker.snapshot()
	if snapshot.Status != "unknown" {
		t.Fatalf("status = %q, want unknown", snapshot.Status)
	}
	response := httptest.NewRecorder()
	tracker.handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("HTTP status = %d, want 503", response.Code)
	}
	tracker.observeCheck("sender-a:target", nil)
	if got := tracker.snapshot().Status; got != "unknown" {
		t.Fatalf("unobserved second target status = %q", got)
	}
	tracker.observeCheck("sender-b:target", errors.New("private storage detail"))
	snapshot = tracker.snapshot()
	if snapshot.Status != "degraded" || strings.Contains(snapshot.Checks["sender-b:target"].Reason, "private") {
		t.Fatalf("failed persistence snapshot = %#v", snapshot)
	}
	tracker.observeCheck("sender-a:target", nil)
	if got := tracker.snapshot().Status; got != "degraded" {
		t.Fatalf("unrelated success cleared failure: %q", got)
	}
	tracker.observeCheck("sender-b:target", nil)
	if got := tracker.snapshot().Status; got != "ready" {
		t.Fatalf("recovered persistence status = %q", got)
	}
}

func TestConfiguredOutputFailureReturnsFirstErrorAndStopsFanout(t *testing.T) {
	tracker := newReadinessTracker()
	tracker.configure(map[string][]string{"probe": {"flaky", "other"}}, nil, nil)
	tracker.setStatus("ready")
	sentinel := errors.New("temporary failure")
	flakyFails := true
	otherCalls := 0
	emitters := map[string]func(message.Message) error{
		"flaky": func(message.Message) error {
			if flakyFails {
				return sentinel
			}
			return nil
		},
		"other": func(message.Message) error {
			otherCalls++
			return nil
		},
	}

	err := emitConfiguredOutputs("probe", []string{"flaky", "other"}, message.Message{}, emitters, tracker)
	if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), `output "flaky"`) {
		t.Fatalf("first output error = %v", err)
	}
	if otherCalls != 0 {
		t.Fatal("later outputs were called after the first output failed")
	}
	if got := tracker.snapshot(); got.Status != "degraded" || got.Outputs["probe"]["flaky"].State != "error" {
		t.Fatalf("after failure, readiness = %#v", got)
	}

	flakyFails = false
	if err := emitConfiguredOutputs("probe", []string{"flaky", "other"}, message.Message{}, emitters, tracker); err != nil {
		t.Fatalf("recovered emission: %v", err)
	}
	if got := tracker.snapshot(); got.Status != "ready" || got.Outputs["probe"]["flaky"].State != "ok" {
		t.Fatalf("after recovery, readiness = %#v", got)
	}
	if otherCalls != 1 {
		t.Fatalf("later output calls = %d, want 1", otherCalls)
	}
}

func TestReadinessMethodsAndConcurrentSnapshots(t *testing.T) {
	tracker := newReadinessTracker()
	tracker.configure(map[string][]string{"probe": {"output"}}, nil, nil)
	tracker.setStatus("ready")
	handler := tracker.handler()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/readyz", nil))
	if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST response = %d, Allow %q", response.Code, response.Header().Get("Allow"))
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodHead, "/readyz", nil))
	if response.Code != http.StatusServiceUnavailable || response.Body.Len() != 0 {
		t.Fatalf("unknown HEAD response = %d with %d body bytes", response.Code, response.Body.Len())
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if (i+j)%2 == 0 {
					tracker.observeOutput("probe", "output", nil)
				} else {
					tracker.observeOutput("probe", "output", errors.New("failed"))
				}
				_ = tracker.snapshot()
			}
		}(i)
	}
	wg.Wait()
}
