package smokeping

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCertificateAlertDeduplicatesAndRecoversAcrossRestart(t *testing.T) {
	events := make(chan AlertWebhookEvent, 8)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var event AlertWebhookEvent
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			http.Error(w, "bad event", http.StatusBadRequest)
			return
		}
		events <- event
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	dir := t.TempDir()
	stateFile := AlertStateFile(dir, "", "site/service\x00certificate-watch")
	pattern, err := CompilePattern("rtt", ">10")
	if err != nil {
		t.Fatal(err)
	}
	watch := &CertificateWatchTarget{
		Path: "site/service", Host: "service.example", Port: 443, Timeout: time.Second,
		WarnBefore: 30 * 24 * time.Hour, Interval: time.Hour,
	}
	cfg := AlertOutputConfig{
		Target: Target{Path: watch.Path, Host: watch.Host, Alerts: []string{"latency"}, CertificateWatch: watch},
		Alerts: map[string]Alert{"latency": {
			Name: "latency", Type: "rtt", Comment: "ordinary probe detector", Pattern: pattern,
		}},
		Webhooks:         []AlertWebhookConfig{{URL: server.URL}},
		CertificateWatch: watch,
		StateFile:        stateFile,
	}
	first, err := NewAlertOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	first.webhookTransport = server.Client().Transport
	now := time.Now().UTC().Truncate(time.Second)
	warning := CertificateWatchResult{
		State: "warning", ExpiresAt: now.Add(24 * time.Hour), Remaining: 24 * time.Hour,
	}
	if err := first.EmitCertificate(warning, now); err != nil {
		t.Fatal(err)
	}
	if len(first.loss) != 1 || len(first.rtt) != 1 || first.previous["latency"] {
		t.Fatalf("certificate event changed the normal probe detector: loss=%+v rtt=%+v previous=%+v",
			first.loss, first.rtt, first.previous)
	}

	restarted, err := NewAlertOutput(context.Background(), cfg)
	if err != nil {
		t.Fatalf("reopen durable certificate state: %v", err)
	}
	restarted.webhookTransport = server.Client().Transport
	ctx, cancel := context.WithCancel(context.Background())
	deliveryDone := make(chan struct{})
	go func() {
		restarted.RunDelivery(ctx)
		close(deliveryDone)
	}()
	defer func() {
		cancel()
		<-deliveryDone
	}()
	readEvent := func() AlertWebhookEvent {
		t.Helper()
		select {
		case event := <-events:
			return event
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for durable certificate notification")
			return AlertWebhookEvent{}
		}
	}
	raised := readEvent()
	if raised.Alert != "certificate" || raised.State != "raised" || raised.Target != watch.Path ||
		!strings.Contains(raised.Comment, "status: warning") {
		t.Fatalf("unexpected certificate raise event: %+v", raised)
	}
	if err := restarted.EmitCertificate(warning, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	select {
	case duplicate := <-events:
		t.Fatalf("duplicate unchanged certificate alert: %+v", duplicate)
	case <-time.After(50 * time.Millisecond):
	}

	failure := CertificateWatchResult{State: "error", Err: context.DeadlineExceeded}
	if err := restarted.EmitCertificate(failure, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	failed := readEvent()
	if failed.State != "raised" || !strings.Contains(failed.Comment, "verification failed") ||
		strings.Contains(failed.Comment, "DeadlineExceeded") {
		t.Fatalf("invalid TLS did not remain an error or leaked internal error detail: %+v", failed)
	}

	healthy := CertificateWatchResult{
		State: "healthy", ExpiresAt: now.Add(365 * 24 * time.Hour), Remaining: 365 * 24 * time.Hour,
	}
	if err := restarted.EmitCertificate(healthy, now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	cleared := readEvent()
	if cleared.State != "cleared" || !strings.Contains(cleared.Comment, "status: healthy") {
		t.Fatalf("unexpected certificate recovery event: %+v", cleared)
	}
}

func TestCertificateAlertRefusesHealthyTransitionForInvalidCheck(t *testing.T) {
	dir := t.TempDir()
	pattern, err := CompilePattern("rtt", ">10")
	if err != nil {
		t.Fatal(err)
	}
	watch := &CertificateWatchTarget{Path: "site/service", Host: "service.example", Port: 443,
		Timeout: time.Second, WarnBefore: time.Hour, Interval: time.Hour}
	cfg := AlertOutputConfig{
		Target:           Target{Path: watch.Path, Host: watch.Host, Alerts: []string{"latency"}},
		Alerts:           map[string]Alert{"latency": {Name: "latency", Pattern: pattern}},
		CertificateWatch: watch,
		StateFile:        AlertStateFile(dir, "", "site/service\x00certificate-watch"),
	}
	output, err := NewAlertOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	errResult := CertificateWatchResult{State: "error", Err: context.DeadlineExceeded}
	if err := output.EmitCertificate(errResult, time.Now()); err != nil {
		t.Fatal(err)
	}
	if output.previous[certificateErrorStateKey] != true {
		t.Fatalf("TLS failure was not retained as error: %+v", output.previous)
	}
	if err := output.EmitCertificate(CertificateWatchResult{State: "healthy"}, time.Now()); err == nil {
		t.Fatal("accepted a healthy transition without a verified certificate")
	}
	if output.previous[certificateErrorStateKey] != true {
		t.Fatalf("invalid TLS observation cleared prior error: %+v", output.previous)
	}
}
