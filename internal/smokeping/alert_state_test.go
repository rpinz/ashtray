package smokeping

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"golang.org/x/sys/unix"
)

func durableAlertFixture(t *testing.T, patternText string) (AlertOutputConfig, string) {
	t.Helper()
	dir := t.TempDir()
	command, events := filepath.Join(dir, "notify"), filepath.Join(dir, "events")
	script := "#!/bin/sh\n[ ! -f '" + filepath.Join(dir, "fail") + "' ] || exit 1\nprintf '%s\\n' \"$6\" >> '" + events + "'\n"
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	pattern, err := CompilePattern("loss", patternText)
	if err != nil {
		t.Fatal(err)
	}
	return AlertOutputConfig{
		Target:     Target{Path: "site/router", Host: "host", Alerts: []string{"loss"}},
		Alerts:     map[string]Alert{"loss": {Name: "loss", Type: "loss", Pattern: pattern, EdgeTrigger: true}},
		Recipients: []AlertRecipient{{Command: command}}, Sender: "agent1",
		StateFile: AlertStateFile(dir, "agent1", "site/router"),
	}, events
}

func openTestAlert(t *testing.T, cfg AlertOutputConfig) *AlertOutput {
	t.Helper()
	output, err := NewAlertOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return output
}

func durableSample(timestamp int64, loss float64) message.Message {
	return message.Message{Type: "fping", TS: float64(timestamp), Data: []map[string]any{
		{"host": "host", "loss": loss, "median": 4.0},
	}}
}

func TestDurableAlertRestartHistoryAndEdges(t *testing.T) {
	cfg, events := durableAlertFixture(t, ">0%,>0%")
	first := openTestAlert(t, cfg)
	if err := first.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	second := openTestAlert(t, cfg)
	if err := second.Emit(durableSample(101, 1)); err != nil {
		t.Fatal(err)
	}
	if len(second.durable.state.Jobs) != 1 || !second.previous["loss"] {
		t.Fatal("restart lost detector history")
	}
	if _, err := os.Stat(events); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("notification delivered before worker ran")
	}
	third := openTestAlert(t, cfg)
	for _, sample := range []message.Message{durableSample(100, 0), durableSample(101, 0), durableSample(102, 1)} {
		if err := third.Emit(sample); err != nil {
			t.Fatal(err)
		}
	}
	if len(third.durable.state.Jobs) != 1 || third.durable.state.Last != 102 {
		t.Fatal("duplicate/older timestamp re-evaluated or edge state lost")
	}
	third.retryDelivery(context.Background())
	fourth := openTestAlert(t, cfg)
	if len(fourth.durable.state.Jobs) != 0 {
		t.Fatal("successful delivery was not persisted")
	}
	if err := fourth.Emit(durableSample(103, 0)); err != nil {
		t.Fatal(err)
	}
	fourth.retryDelivery(context.Background())
	raw, err := os.ReadFile(events)
	if err != nil || string(raw) != "1\n0\n" {
		t.Fatalf("raise/clear delivery: %q (%v)", raw, err)
	}
	info, err := os.Stat(cfg.StateFile)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("state permissions: %v (%v)", info, err)
	}
}

func TestDurableAlertDeliveryFailureAndCrashDuplicates(t *testing.T) {
	cfg, events := durableAlertFixture(t, ">0%")
	fail := filepath.Join(filepath.Dir(events), "fail")
	if err := os.WriteFile(fail, nil, 0600); err != nil {
		t.Fatal(err)
	}
	first := openTestAlert(t, cfg)
	if err := first.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	first.retryDelivery(context.Background())
	second := openTestAlert(t, cfg)
	if len(second.durable.state.Jobs) != 1 {
		t.Fatal("failed notification lost on restart")
	}
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}
	// Simulate process death after the side effect, before queue removal.
	if err := second.deliver(second.durable.state.Jobs[0]); err != nil {
		t.Fatal(err)
	}
	third := openTestAlert(t, cfg)
	third.retryDelivery(context.Background())
	raw, err := os.ReadFile(events)
	if err != nil || string(raw) != "1\n1\n" || len(openTestAlert(t, cfg).durable.state.Jobs) != 0 {
		t.Fatalf("at-least-once replay: %q (%v)", raw, err)
	}
}

func TestDurableAlertPersistenceFailureIsNotAcknowledged(t *testing.T) {
	cfg, events := durableAlertFixture(t, ">0%")
	output := openTestAlert(t, cfg)
	dir := filepath.Dir(cfg.StateFile)
	if err := os.Rename(dir, dir+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := output.Emit(durableSample(100, 1)); err == nil {
			t.Fatal("failed state write acknowledged")
		}
	}
	output.retryDelivery(context.Background())
	if output.durable.state.Last != 0 {
		t.Fatal("failed write advanced timestamp")
	}
	if _, err := os.Stat(events); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed write delivered a notification")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+".saved", dir); err != nil {
		t.Fatal(err)
	}
	restarted := openTestAlert(t, cfg)
	if err := restarted.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	if len(restarted.durable.state.Jobs) != 1 {
		t.Fatal("recovery lost pending evaluation")
	}
}

func TestDurableAlertIndependentSenders(t *testing.T) {
	cfg, _ := durableAlertFixture(t, ">0%")
	first := openTestAlert(t, cfg)
	cfg.Sender = "agent2"
	cfg.StateFile = AlertStateFile(filepath.Dir(filepath.Dir(cfg.StateFile)), cfg.Sender, cfg.Target.Path)
	second := openTestAlert(t, cfg)
	for _, output := range []*AlertOutput{first, second} {
		if err := output.Emit(durableSample(100, 1)); err != nil {
			t.Fatal(err)
		}
		if len(output.durable.state.Jobs) != 1 ||
			!strings.Contains(output.durable.state.Jobs[0].Args[1], output.config.Sender) {
			t.Fatal("sender state or notification identity mixed")
		}
	}
	if err := first.Emit(durableSample(101, 0)); err != nil {
		t.Fatal(err)
	}
	if !second.previous["loss"] {
		t.Fatal("one sender cleared another sender's edge")
	}
}

func TestDurableAlertRejectsChangedConfigAndUnsafeState(t *testing.T) {
	for _, change := range []string{"pattern", "matcher", "recipient", "corrupt", "permissions", "symlink", "directory"} {
		t.Run(change, func(t *testing.T) {
			cfg, _ := durableAlertFixture(t, ">0%")
			openTestAlert(t, cfg)
			switch change {
			case "pattern":
				cfg.Alerts["loss"] = Alert{Name: "loss", Type: "loss", Pattern: mustLossPattern(t, ">50%"), EdgeTrigger: true}
			case "matcher":
				alert := cfg.Alerts["loss"]
				alert.Matcher, _ = CompileMatcher("CheckLoss(l=>10,x=>2)")
				cfg.Alerts["loss"] = alert
			case "recipient":
				cfg.Recipients = []AlertRecipient{{Command: "/bin/true"}}
			case "corrupt":
				if err := os.WriteFile(cfg.StateFile, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			case "permissions":
				if err := os.Chmod(cfg.StateFile, 0644); err != nil {
					t.Fatal(err)
				}
			case "directory":
				if err := os.Chmod(filepath.Dir(cfg.StateFile), 0755); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Rename(cfg.StateFile, cfg.StateFile+".saved"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(cfg.StateFile+".saved", cfg.StateFile); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := NewAlertOutput(context.Background(), cfg); err == nil {
				t.Fatal("unsafe or changed state silently accepted")
			}
		})
	}
}

func mustLossPattern(t *testing.T, text string) Pattern {
	t.Helper()
	pattern, err := CompilePattern("loss", text)
	if err != nil {
		t.Fatal(err)
	}
	return pattern
}

func TestDurableAlertQueueBackpressure(t *testing.T) {
	cfg, _ := durableAlertFixture(t, ">0%")
	output := openTestAlert(t, cfg)
	job := alertJob{Name: "loss", Command: "/bin/true"}
	for i := 0; i < alertQueueLimit; i++ {
		output.durable.state.Jobs = append(output.durable.state.Jobs, job)
	}

	if err := output.saveState(output.durable.state); err != nil {
		t.Fatal(err)
	}
	if err := output.Emit(durableSample(100, 1)); err == nil || output.durable.state.Last != 0 {
		t.Fatal("full queue advanced detector")
	}
	output.retryDelivery(context.Background())
	if len(output.durable.state.Jobs) != alertQueueLimit-16 {
		t.Fatal("delivery pass was not bounded")
	}
	if err := output.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
}

func TestDurableAlertWorkerDrainsBacklog(t *testing.T) {
	cfg, _ := durableAlertFixture(t, ">0%")
	output := openTestAlert(t, cfg)
	for i := 0; i < 17; i++ {
		output.durable.state.Jobs = append(output.durable.state.Jobs, alertJob{Name: "loss", Command: "/bin/true"})
	}
	if err := output.saveState(output.durable.state); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); output.RunDelivery(ctx) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		output.mu.Lock()
		remaining := len(output.durable.state.Jobs)
		output.mu.Unlock()
		if remaining == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("delivery stalled with %d queued jobs", remaining)
		}
		time.Sleep(time.Millisecond)
	}
	if len(openTestAlert(t, cfg).durable.state.Jobs) != 0 {
		t.Fatal("drained queue was not persisted")
	}
}

func TestDurableAlertDeliveryDoesNotBlockEvaluation(t *testing.T) {
	cfg, events := durableAlertFixture(t, ">0%")
	dir := filepath.Dir(events)
	started, fifo := filepath.Join(dir, "started"), filepath.Join(dir, "block")
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nif [ ! -f '" + started + "' ]; then\nprintf started > '" + started +
		"'\nread token < '" + fifo + "'\nfi\nprintf '%s\\n' \"$6\" >> '" + events + "'\n"
	if err := os.WriteFile(cfg.Recipients[0].Command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	output, err := NewAlertOutput(ctx, cfg)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); output.RunDelivery(ctx) }()
	defer func() { cancel(); <-done }()
	if err := output.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("delivery did not start")
		}
		time.Sleep(time.Millisecond)
	}
	evaluated := make(chan error, 1)
	go func() { evaluated <- output.Emit(durableSample(101, 0)) }()
	select {
	case err := <-evaluated:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked notification held up state persistence")
	}
	restarted := openTestAlert(t, cfg)
	if restarted.durable.state.Last != 101 || len(restarted.durable.state.Jobs) != 2 {
		t.Fatal("new sample or in-flight delivery was lost")
	}
	release, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = release.WriteString("continue\n")
	_ = release.Close()
	if err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for {
		output.mu.Lock()
		pending := len(output.durable.state.Jobs)
		output.mu.Unlock()
		if pending == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("delivery did not drain concurrent samples")
		}
		time.Sleep(time.Millisecond)
	}
	restarted = openTestAlert(t, cfg)
	if restarted.durable.state.Last != 101 || restarted.previous["loss"] || len(restarted.durable.state.Jobs) != 0 {
		t.Fatal("delivery removal overwrote concurrent detector state")
	}
}
