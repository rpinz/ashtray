package smokeping

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
)

func TestAlertPriorityAndSuppressedState(t *testing.T) {
	dir := t.TempDir()
	command, log := filepath.Join(dir, "notify"), filepath.Join(dir, "events")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf '%s\\n' \"$1\" >> \"$ALERT_LOG\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALERT_LOG", log)
	high, _ := CompilePattern("loss", ">50%")
	low, _ := CompilePattern("loss", ">0%")
	output, err := NewAlertOutput(context.Background(), AlertOutputConfig{
		Target: Target{Path: "host", Host: "host", Alerts: []string{"low", "high", "unprioritized"}},
		Alerts: map[string]Alert{
			"high":          {Type: "loss", Pattern: high, Priority: 1, EdgeTrigger: true},
			"low":           {Type: "loss", Pattern: low, Priority: 2, EdgeTrigger: true},
			"unprioritized": {Type: "loss", Pattern: low},
		},
		Recipients: []AlertRecipient{{Command: command}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, loss := range []float64{.8, .2, 0} {
		if err := output.Emit(message.Message{Type: "fping", Data: []map[string]any{{"host": "host", "loss": loss, "median": 4.0}}}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "unprioritized\nhigh\nunprioritized\nhigh\nlow\n" {
		t.Fatalf("unexpected alert priority sequence: %s", strings.TrimSpace(string(data)))
	}
}
