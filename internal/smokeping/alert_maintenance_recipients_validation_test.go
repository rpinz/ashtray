package smokeping

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestMaintenanceRecipientsValidation(t *testing.T) {
	tests := []struct {
		name string
		edit func(*AlertOutputConfig)
		want bool
	}{
		{"command only", func(c *AlertOutputConfig) {
			c.Webhooks = nil
			c.Recipients = []AlertRecipient{{Command: "/bin/true"}}
		}, true},
		{"email only", func(c *AlertOutputConfig) {
			c.Webhooks = nil
			c.Recipients = []AlertRecipient{{Email: "ops@example.test"}}
			c.From, c.Sendmail = "alerts@example.test", "/bin/true"
		}, true},
		{"no destinations", func(c *AlertOutputConfig) { c.Webhooks = nil }, false},
		{"relative command", func(c *AlertOutputConfig) {
			c.Recipients = []AlertRecipient{{Command: "true"}}
		}, false},
		{"relative sendmail", func(c *AlertOutputConfig) {
			c.Recipients = []AlertRecipient{{Email: "ops@example.test"}}
			c.From, c.Sendmail = "alerts@example.test", "sendmail"
		}, false},
		{"too many recipients", func(c *AlertOutputConfig) {
			c.Recipients = make([]AlertRecipient, 101)
		}, false},
		{"invalid sender address", func(c *AlertOutputConfig) {
			c.Recipients = []AlertRecipient{{Email: "ops@example.test"}}
			c.From = "invalid"
		}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now().UTC()
			cfg := maintenanceAlertFixture(t, now.Add(time.Hour), now.Add(2*time.Hour), "https://example.test/hook")
			tc.edit(&cfg)
			out, err := NewAlertOutput(context.Background(), cfg)
			if (err == nil) != tc.want {
				t.Fatalf("configuration result: %v", err)
			}
			if out != nil {
				defer out.Close()
			}
		})
	}
}

func TestMaintenanceFreezesRecipientConfiguration(t *testing.T) {
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(time.Hour), now.Add(2*time.Hour), "https://example.test/hook")
	cfg.Recipients = []AlertRecipient{{Command: "/bin/true"}}
	out := openTestAlert(t, cfg)
	defer out.Close()
	cfg.Recipients[0].Command = "/bin/false"
	alert := cfg.Alerts["loss"]
	alert.Comment = "changed"
	cfg.Alerts["loss"] = alert
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	if out.durable.state.Jobs[0].Command != "/bin/true" || out.durable.state.Jobs[1].Webhook.Event.Comment == "changed" {
		t.Fatal("external config mutation changed the active destinations or payload")
	}
}

func TestMaintenanceRejectsCorruptRecipientPayload(t *testing.T) {
	now := time.Now().UTC()
	cfg := maintenanceAlertFixture(t, now.Add(time.Hour), now.Add(2*time.Hour), "https://example.test/hook")
	cfg.Recipients = []AlertRecipient{{Command: "/bin/true"}}
	out := openTestAlert(t, cfg)
	if err := out.Emit(durableSample(100, 1)); err != nil {
		t.Fatal(err)
	}
	state := out.durable.state
	state.Jobs[0].Args[5] = "0"
	if err := out.saveState(state); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAlertOutput(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "payload") {
		t.Fatalf("corrupt transition accepted: %v", err)
	}
}
