package smokeping

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func freshnessAlertFixture(t *testing.T) (SenderFreshnessAlertConfig, string) {
	t.Helper()
	dir := t.TempDir()
	command, events := filepath.Join(dir, "notify"), filepath.Join(dir, "events")
	script := "#!/bin/sh\nprintf '%s %s %s %s\\n' \"$1\" \"$2\" \"$3\" \"$4\" >> '" + events + "'\n"
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return SenderFreshnessAlertConfig{
		Sender: "agent1", Target: "site/router", Recipients: []AlertRecipient{{Command: command}},
		StateFile: SenderFreshnessAlertStateFile(dir, "agent1", "site/router"),
	}, events
}

func TestSenderFreshnessAlertNoDestination(t *testing.T) {
	tracker := freshnessTracker(t, time.Unix(1000, 0))
	if _, err := NewSenderFreshnessAlert(context.Background(), tracker, SenderFreshnessAlertConfig{
		Sender: "agent1", Target: "site/router", StateFile: "/unused/state",
	}); err == nil {
		t.Fatal("accepted missing destination")
	}
}

func TestSenderFreshnessAlertInitialFreshDoesNotRecover(t *testing.T) {
	start := time.Unix(1000, 0)
	tracker := freshnessTracker(t, start)
	out := &AlertOutput{durable: &alertDurable{
		wake:  make(chan struct{}, 1),
		state: alertState{Previous: make(map[string]bool)},
	}}
	alert := &SenderFreshnessAlert{tracker: tracker, output: out}
	if err := alert.Check(start); err != nil {
		t.Fatal(err)
	}
	if !tracker.Observe(start, start) {
		t.Fatal("fresh sample rejected")
	}
	if err := alert.Check(start); err != nil {
		t.Fatal(err)
	}
	if len(out.durable.state.Jobs) != 0 || out.durable.state.Previous[senderSilenceAlert] {
		t.Fatal("initial freshness produced a recovery")
	}
}

func TestSenderFreshnessAlertConcurrentObserve(t *testing.T) {
	start := time.Unix(1000, 0)
	tracker := freshnessTracker(t, start)
	out := &AlertOutput{durable: &alertDurable{
		wake: make(chan struct{}, 1), state: alertState{Previous: make(map[string]bool)},
	}}
	alert := &SenderFreshnessAlert{tracker: tracker, output: out}
	now := start.Add(time.Second)
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < cap(errs); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tracker.Observe(now, now)
			errs <- alert.Check(now)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(out.durable.state.Jobs) != 0 {
		t.Fatal("startup or fresh observations generated notifications")
	}
}

func freshnessTracker(t *testing.T, start time.Time) *SenderFreshness {
	t.Helper()
	tracker, err := NewSenderFreshness(start, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return tracker
}

func freshnessAlert(t *testing.T, tracker *SenderFreshness, cfg SenderFreshnessAlertConfig) *SenderFreshnessAlert {
	t.Helper()
	alert, err := NewSenderFreshnessAlert(context.Background(), tracker, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return alert
}

func TestSenderFreshnessAlertTransitionsAndRestart(t *testing.T) {
	cfg, events := freshnessAlertFixture(t)
	start := time.Unix(1000, 0)
	tracker := freshnessTracker(t, start)
	first := freshnessAlert(t, tracker, cfg)
	for _, now := range []time.Time{start, start.Add(29 * time.Second)} {
		if err := first.Check(now); err != nil {
			t.Fatal(err)
		}
	}
	if len(first.output.durable.state.Jobs) != 0 {
		t.Fatal("startup unknown generated an alert")
	}
	stale := start.Add(30 * time.Second)
	if err := first.Check(stale); err != nil {
		t.Fatal(err)
	}
	if err := first.Check(stale); err != nil {
		t.Fatal(err)
	}
	if len(first.output.durable.state.Jobs) != 1 {
		t.Fatal("stale edge was not deduplicated")
	}
	// A restarted tracker is unknown during its startup grace. It must not
	// clear the persisted silence, even while the raise awaits delivery.
	restartedTracker := freshnessTracker(t, stale)
	second := freshnessAlert(t, restartedTracker, cfg)
	if err := second.Check(stale.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(second.output.durable.state.Jobs) != 1 || !second.output.durable.state.Previous[senderSilenceAlert] {
		t.Fatal("unknown cleared or duplicated a persisted alert")
	}
	recovered := stale.Add(2 * time.Second)
	if !restartedTracker.Observe(recovered, recovered) {
		t.Fatal("fresh sample rejected")
	}
	if err := second.Check(recovered); err != nil {
		t.Fatal(err)
	}
	if err := second.Check(recovered); err != nil {
		t.Fatal(err)
	}
	if len(second.output.durable.state.Jobs) != 2 {
		t.Fatal("missing or duplicate recovery")
	}
	if err := second.Check(stale); err == nil {
		t.Fatal("accepted a backwards clock")
	}
	if _, err := os.Stat(events); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("sent a notification before delivery was started")
	}
	second.output.retryDelivery(context.Background())
	raw, err := os.ReadFile(events)
	if err != nil || string(raw) != "sender-silence agent1 site/router 1\nsender-silence agent1 site/router 0\n" {
		t.Fatalf("command events: %q, %v", raw, err)
	}
	third := freshnessAlert(t, restartedTracker, cfg)
	if len(third.output.durable.state.Jobs) != 0 {
		t.Fatal("successful delivery was not checkpointed")
	}
	info, err := os.Stat(cfg.StateFile)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("state is not private: %v", err)
	}
}

type freshnessRoundTrip func(*http.Request) (*http.Response, error)

func (f freshnessRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSenderFreshnessAlertWebhookRetryAndPayload(t *testing.T) {
	cfg, _ := freshnessAlertFixture(t)
	cfg.Recipients = nil
	cfg.Webhooks = []AlertWebhookConfig{{URL: "https://example.invalid/?token=secret"}}
	start := time.Unix(1000, 0)
	tracker := freshnessTracker(t, start)
	first := freshnessAlert(t, tracker, cfg)
	var events []AlertWebhookEvent
	fail := true
	transport := freshnessRoundTrip(func(req *http.Request) (*http.Response, error) {
		var event AlertWebhookEvent
		if err := json.NewDecoder(req.Body).Decode(&event); err != nil {
			t.Fatal(err)
		}
		if req.Header.Get("Idempotency-Key") != event.ID || event.ID == "" {
			t.Fatal("missing webhook idempotency key")
		}
		events = append(events, event)
		status := http.StatusOK
		if fail {
			status = http.StatusServiceUnavailable
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})
	first.output.webhookTransport = transport
	now := start.Add(30 * time.Second)
	if err := first.Check(now); err != nil {
		t.Fatal(err)
	}
	first.output.retryDelivery(context.Background())
	second := freshnessAlert(t, tracker, cfg)
	second.output.webhookTransport = transport
	if len(second.output.durable.state.Jobs) != 1 {
		t.Fatal("failed notification lost on restart")
	}
	fail = false
	// Simulate a crash after the side effect, before checkpointing.
	if err := second.output.deliver(second.output.durable.state.Jobs[0]); err != nil {
		t.Fatal(err)
	}
	third := freshnessAlert(t, tracker, cfg)
	third.output.webhookTransport = transport
	third.output.retryDelivery(context.Background())
	now = now.Add(time.Second)
	if !tracker.Observe(now, now) {
		t.Fatal("fresh sample rejected")
	}
	if err := third.Check(now); err != nil {
		t.Fatal(err)
	}
	third.output.retryDelivery(context.Background())
	if len(events) != 4 || events[0].ID != events[1].ID || events[1].ID != events[2].ID || events[2].ID == events[3].ID {
		t.Fatalf("unexpected webhook retry IDs: %+v", events)
	}
	for i, event := range events {
		want := "raised"
		if i == 3 {
			want = "cleared"
		}
		if event.Alert != senderSilenceAlert || event.State != want || event.Sender != "agent1" ||
			event.Target != "site/router" || event.Host != "" || len(event.Loss) != 0 || len(event.RTT) != 0 {
			t.Fatalf("unexpected assignment event: %+v", event)
		}
	}
	data, err := os.ReadFile(cfg.StateFile)
	if err != nil || strings.Contains(string(data), "secret") {
		t.Fatalf("endpoint leaked to state: %v", err)
	}
}

func TestSenderFreshnessAlertEmailDelivery(t *testing.T) {
	cfg, _ := freshnessAlertFixture(t)
	dir := filepath.Dir(filepath.Dir(cfg.StateFile))
	mailbox, sendmail := filepath.Join(dir, "mail"), filepath.Join(dir, "sendmail")
	if err := os.WriteFile(sendmail, []byte("#!/bin/sh\ncat >> '"+mailbox+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg.Recipients = []AlertRecipient{{Email: "operator@example.com"}}
	cfg.From, cfg.Sendmail = "alerts@example.com", sendmail
	start := time.Unix(1000, 0)
	out := freshnessAlert(t, freshnessTracker(t, start), cfg)
	if err := out.Check(start.Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	out.output.retryDelivery(context.Background())
	body, err := os.ReadFile(mailbox)
	if err != nil || !strings.Contains(string(body), "To: operator@example.com") ||
		!strings.Contains(string(body), "Sender agent1 is silent for target site/router.") ||
		!strings.Contains(string(body), "Subject: [SmokeAlert] sender agent1 is silent for site/router") {
		t.Fatalf("unexpected email: %q, %v", body, err)
	}
}

func TestSenderFreshnessAlertRejectsConfigurationAndQueuePressure(t *testing.T) {
	cfg, _ := freshnessAlertFixture(t)
	start := time.Unix(1000, 0)
	tracker := freshnessTracker(t, start)
	noDestination := cfg
	noDestination.Recipients = nil
	if _, err := NewSenderFreshnessAlert(context.Background(), tracker, noDestination); err == nil {
		t.Fatal("accepted missing destination")
	}
	bad := cfg
	bad.StateFile = "relative"
	if _, err := NewSenderFreshnessAlert(context.Background(), tracker, bad); err == nil {
		t.Fatal("accepted relative state path")
	}
	out := freshnessAlert(t, tracker, cfg)
	for i := 0; i < alertQueueLimit; i++ {
		out.output.durable.state.Jobs = append(out.output.durable.state.Jobs, alertJob{Name: senderSilenceAlert, Command: "/bin/true"})
	}
	if err := out.output.saveState(out.output.durable.state); err != nil {
		t.Fatal(err)
	}
	if err := out.Check(start.Add(30 * time.Second)); err == nil || out.output.durable.state.Previous[senderSilenceAlert] {
		t.Fatal("queue pressure lost a transition")
	}
	out.output.durable.state.Jobs = nil
	if err := out.Check(start.Add(30 * time.Second)); err != nil || !out.output.durable.state.Previous[senderSilenceAlert] {
		t.Fatalf("retry did not queue transition: %v", err)
	}
	changed := cfg
	changed.Recipients = []AlertRecipient{{Command: "/bin/true"}}
	if _, err := NewSenderFreshnessAlert(context.Background(), tracker, changed); err == nil {
		t.Fatal("accepted changed destinations for pending state")
	}
	differentInterval, _ := NewSenderFreshness(start, 11*time.Second)
	if _, err := NewSenderFreshnessAlert(context.Background(), differentInterval, cfg); err == nil {
		t.Fatal("accepted changed freshness interval")
	}
	changed = cfg
	changed.Target = "site/other"
	if _, err := NewSenderFreshnessAlert(context.Background(), tracker, changed); err == nil {
		t.Fatal("accepted changed target for pending state")
	}
}

func TestSenderFreshnessAlertAssignmentIdentity(t *testing.T) {
	cfg, _ := freshnessAlertFixture(t)
	dir := filepath.Dir(filepath.Dir(cfg.StateFile))
	other := cfg
	other.Target = "site/other"
	other.StateFile = SenderFreshnessAlertStateFile(dir, other.Sender, other.Target)
	start := time.Unix(1000, 0)
	tracker1, tracker2 := freshnessTracker(t, start), freshnessTracker(t, start)
	first, second := freshnessAlert(t, tracker1, cfg), freshnessAlert(t, tracker2, other)
	if !tracker2.Observe(start.Add(29*time.Second), start.Add(29*time.Second)) {
		t.Fatal("fresh sample rejected")
	}
	if err := first.Check(start.Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := second.Check(start.Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(first.output.durable.state.Jobs) != 1 || len(second.output.durable.state.Jobs) != 0 {
		t.Fatal("one target's silence affected the other target")
	}
	restarted := freshnessAlert(t, freshnessTracker(t, start.Add(30*time.Second)), other)
	if err := restarted.Check(start.Add(31 * time.Second)); err != nil || len(restarted.output.durable.state.Jobs) != 0 {
		t.Fatalf("other target inherited silence across restart: %v", err)
	}
}

func TestSenderFreshnessAlertAssignmentPaths(t *testing.T) {
	dir := "/runtime"
	paths := []string{
		SenderFreshnessAlertStateFile(dir, "agent1", "site/router"),
		SenderFreshnessAlertStateFile(dir, "agent1", "site/other"),
		SenderFreshnessAlertStateFile(dir, "agent2", "site/router"),
		SenderFreshnessAlertStateFile(dir, "a", "bc"),
		SenderFreshnessAlertStateFile(dir, "ab", "c"),
		SenderFreshnessAlertStateFile(dir, "a\x00b", "c"),
		SenderFreshnessAlertStateFile(dir, "a", "b\x00c"),
	}
	seen := make(map[string]bool)
	for _, path := range paths {
		if seen[path] || filepath.Dir(path) != filepath.Join(dir, "ashtray-smokeping-sender-freshness") {
			t.Fatalf("duplicate or unsafe assignment path %q", path)
		}
		seen[path] = true
	}
}

func TestSenderFreshnessAlertConcurrentChecks(t *testing.T) {
	cfg, _ := freshnessAlertFixture(t)
	start := time.Unix(1000, 0)
	out := freshnessAlert(t, freshnessTracker(t, start), cfg)
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < cap(errs); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- out.Check(start.Add(30 * time.Second))
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(out.output.durable.state.Jobs) != 1 {
		t.Fatal("concurrent checks duplicated a transition")
	}
}

func TestSenderFreshnessAlertInvalidTarget(t *testing.T) {
	tracker := freshnessTracker(t, time.Unix(1000, 0))
	for _, target := range []string{"", " ", "site/\x00target", "site/\ntarget", "site/\xff", strings.Repeat("x", 1025)} {
		cfg := SenderFreshnessAlertConfig{Sender: "agent1", Target: target, StateFile: "/unused/state",
			Recipients: []AlertRecipient{{Command: "/bin/true"}}}
		if _, err := NewSenderFreshnessAlert(context.Background(), tracker, cfg); err == nil {
			t.Fatalf("accepted invalid target %q", target)
		}
	}
}

func TestSenderFreshnessAlertPersistenceFailure(t *testing.T) {
	cfg, _ := freshnessAlertFixture(t)
	start := time.Unix(1000, 0)
	tracker := freshnessTracker(t, start)
	out := freshnessAlert(t, tracker, cfg)
	dir := filepath.Dir(cfg.StateFile)
	if err := os.Rename(dir, dir+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := out.Check(start.Add(30 * time.Second)); err == nil {
			t.Fatal("persistence failure was acknowledged")
		}
	}
	if len(out.output.durable.state.Jobs) != 0 || out.output.durable.state.Previous[senderSilenceAlert] {
		t.Fatal("failed persistence advanced state")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+".saved", dir); err != nil {
		t.Fatal(err)
	}
	restarted := freshnessAlert(t, tracker, cfg)
	if err := restarted.Check(start.Add(30 * time.Second)); err != nil || len(restarted.output.durable.state.Jobs) != 1 {
		t.Fatalf("failed transition not retried on restart: %v", err)
	}
}
