package smokeping

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
)

func TestAlertSendmail(t *testing.T) {
	dir := t.TempDir()
	command, args, mail := filepath.Join(dir, "sendmail"), filepath.Join(dir, "args"), filepath.Join(dir, "mail")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$ALERT_ARGS\"\ncat >> \"$ALERT_MAIL\"\n"
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALERT_ARGS", args)
	t.Setenv("ALERT_MAIL", mail)
	pattern, err := CompilePattern("loss", ">0%")
	if err != nil {
		t.Fatal(err)
	}
	output, err := NewAlertOutput(context.Background(), AlertOutputConfig{
		Target:     Target{Path: "site/router", Host: "host", Alerts: []string{"loss"}, Recipients: []AlertRecipient{{Email: "other@example.net"}}},
		Alerts:     map[string]Alert{"loss": {Name: "loss", Type: "loss", Comment: "packet loss", PatternText: ">0%", Pattern: pattern}},
		Recipients: []AlertRecipient{{Email: "ops@example.net"}}, From: "alerts@example.net", Sendmail: command,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := output.Emit(message.Message{Type: "fping", Data: []map[string]any{{"host": "host", "loss": .5, "median": 4.0}}}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "-f\nalerts@example.net\nops@example.net,other@example.net\n") != 2 {
		t.Fatalf("unexpected sendmail arguments: %q", data)
	}
	data, err = os.ReadFile(mail)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "Subject: [SmokeAlert] loss is active on site.router") != 2 ||
		!strings.Contains(string(data), "loss: 50%\nrtt: 4ms") || !strings.Contains(string(data), "packet loss") {
		t.Fatalf("unexpected alert mail: %q", data)
	}
}
