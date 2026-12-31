package smokeping

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
)

func TestAlertCommandsAndEdges(t *testing.T) {
	dir := t.TempDir()
	command, log := filepath.Join(dir, "notify"), filepath.Join(dir, "events")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$ALERT_LOG\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALERT_LOG", log)
	pattern, err := CompilePattern("loss", ">0%")
	if err != nil {
		t.Fatal(err)
	}
	cfg := AlertOutputConfig{
		Target:     Target{Path: "site/router", Host: "host", Alerts: []string{"loss"}},
		Alerts:     map[string]Alert{"loss": {Name: "loss", Type: "loss", Pattern: pattern, EdgeTrigger: true}},
		Recipients: []AlertRecipient{{Command: command}},
	}
	output, err := NewAlertOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []map[string]any{
		{"host": "host", "loss": .5, "median": 4.0},
		{"host": "host", "loss": .5, "median": 4.0},
		{"host": "host", "loss": 0.0, "median": 2.0},
	} {
		if err := output.Emit(message.Message{Type: "fping", Data: []map[string]any{row}}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"loss", "site.router", "loss: 50%", "rtt: 4ms", "host", "1",
		"loss", "site.router", "loss: 0%", "rtt: 2ms", "host", "0"}
	if got := strings.Split(strings.TrimSpace(string(data)), "\n"); !reflect.DeepEqual(got, want) {
		t.Fatalf("command arguments: %#v", got)
	}
	if err := output.Emit(message.Message{Type: "fping", Data: []map[string]any{{"host": "host", "loss": .5}}}); err == nil {
		t.Fatal("missing median accepted")
	}
}

func TestAlertStartupUnknownAndCommandFailure(t *testing.T) {
	pattern, err := CompilePattern("rtt", "==S,==U")
	if err != nil {
		t.Fatal(err)
	}

	cfg := AlertOutputConfig{Target: Target{Path: "site", Host: "host", Alerts: []string{"offline"}},
		Alerts:     map[string]Alert{"offline": {Name: "offline", Type: "rtt", Pattern: pattern}},
		Recipients: []AlertRecipient{{Command: "/bin/false"}}}
	output, err := NewAlertOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	err = output.Emit(message.Message{Type: "fping", Data: []map[string]any{{"host": "host", "loss": 1.0}}})
	if err == nil || !strings.Contains(err.Error(), "command") {
		t.Fatalf("expected command failure: %v", err)
	}
	cfg.Recipients = []AlertRecipient{{Command: "missing-smokeping-notifier"}}
	if _, err := NewAlertOutput(context.Background(), cfg); err == nil {
		t.Fatal("missing command accepted")
	}
}

func TestConfiguredRatioMatcherNotifications(t *testing.T) {
	dir := t.TempDir()
	command, log := filepath.Join(dir, "notify"), filepath.Join(dir, "events")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf '%s\\n' \"$1 $6\" >> \"$ALERT_LOG\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALERT_LOG", log)
	section := strings.ReplaceAll(alertSection, "|/bin/true", "|"+command)
	section = strings.Replace(section, "type = loss\npattern = ==0%,>20%", "type = matcher\npattern = Avgratio(historic=>1,current=>1,comparator=>'>',percentage=>150)", 1)
	config := strings.Replace(minimalConfig, "*** Targets ***", section+"*** Targets ***", 1)
	config = strings.Replace(config, "probe = FPing", "probe = FPing\nalerts = packetloss", 1)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	output, err := NewAlertOutput(context.Background(), AlertOutputConfig{
		Target: cfg.Targets[0], Alerts: cfg.Alerts, Recipients: cfg.AlertRecipients,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, median := range []float64{10, 20, 10} {
		if err := output.Emit(message.Message{Type: "fping", Data: []map[string]any{
			{"host": cfg.Targets[0].Host, "loss": 0.0, "median": median},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "packetloss 1\npacketloss 0\n"; got != want {
		t.Fatalf("notifications = %q, want %q", got, want)
	}
}
