package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestStandaloneSenderSilenceWebhookConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	content := fmt.Sprintf(`*** General ***
datadir = %s
sender_silence_alert = yes
alert_webhook_file = webhooks
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /bin/true
*** Targets ***
probe = FPing
+ site
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "webhooks"), []byte("https://example.test/notify\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SmokeSenderSilenceAlert == nil || len(cfg.SmokeSenderSilenceAlert.Webhooks) != 1 || len(cfg.SmokeRemoteAlerts) != 0 {
		t.Fatalf("standalone silence webhook not wired: %#v", cfg.SmokeSenderSilenceAlert)
	}
	now := time.Now()
	tracker, err := smokeping.NewSenderFreshness(now.Add(-time.Minute), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	alertCfg := *cfg.SmokeSenderSilenceAlert
	alertCfg.Sender, alertCfg.Target = "agent", "site"
	alertCfg.StateFile = smokeping.SenderFreshnessAlertStateFile(dir, alertCfg.Sender, alertCfg.Target)
	alert, err := smokeping.NewSenderFreshnessAlert(context.Background(), tracker, alertCfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := alert.Check(now); err != nil {
		t.Fatal(err)
	}
	state, err := os.ReadFile(alertCfg.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(state), `"sender-silence":true`) || !strings.Contains(string(state), `"Webhook":`) {
		t.Fatalf("silence did not persist a webhook notification: %s", state)
	}
}

func TestWebhookFileWithoutAnyConsumerIsRejected(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	content := fmt.Sprintf(`*** General ***
datadir = %s
alert_webhook_file = webhooks
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /bin/true
*** Targets ***
probe = FPing
+ site
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSmokePingConfig(dir, path); err == nil || !strings.Contains(err.Error(), "alert_webhook_file requires") {
		t.Fatalf("webhook without consumer accepted: %v", err)
	}
	unusedDetector := strings.Replace(content, "*** Targets ***", `*** Alerts ***
+ loss
type = loss
pattern = >0%
comment = loss
*** Targets ***`, 1)
	if err := os.WriteFile(path, []byte(unusedDetector), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSmokePingConfig(dir, path); err == nil || !strings.Contains(err.Error(), "alert_webhook_file requires") {
		t.Fatalf("webhook with unused detector accepted: %v", err)
	}
}
