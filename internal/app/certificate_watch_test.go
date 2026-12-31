package app

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestRunCertificateWatchChecksImmediatelyAndPersistsState(t *testing.T) {
	dir := t.TempDir()
	pattern, err := smokeping.CompilePattern("rtt", ">1")
	if err != nil {
		t.Fatal(err)
	}
	watch := smokeping.CertificateWatchTarget{
		Path: "site/service", Host: "service.example", Port: 443,
		Timeout: time.Second, WarnBefore: 24 * time.Hour, Interval: time.Hour,
	}
	stateFile := smokeping.AlertStateFile(dir, "", watch.Path+"\x00certificate-watch")
	output, err := smokeping.NewAlertOutput(context.Background(), smokeping.AlertOutputConfig{
		Target: smokeping.Target{Path: watch.Path, Host: watch.Host, Alerts: []string{"latency"}},
		Alerts: map[string]smokeping.Alert{"latency": {
			Name: "latency", Pattern: pattern,
		}},
		CertificateWatch: &watch, StateFile: stateFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	err = runCertificateWatchWithCheck(ctx, watch, output, make(chan struct{}, 1),
		func(_ context.Context, got smokeping.CertificateWatchTarget, _ time.Time) smokeping.CertificateWatchResult {
			calls++
			if got.Host != watch.Host || got.Path != watch.Path {
				t.Errorf("watcher used unexpected local target: %+v", got)
			}
			time.AfterFunc(10*time.Millisecond, cancel)
			return smokeping.CertificateWatchResult{
				State: "healthy", ExpiresAt: time.Now().Add(24 * time.Hour), Remaining: 24 * time.Hour,
			}
		})
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("watcher checks=%d, want one immediate check", calls)
	}
	if _, err := os.Stat(stateFile); err != nil {
		t.Fatalf("certificate state was not persisted: %v", err)
	}
}
