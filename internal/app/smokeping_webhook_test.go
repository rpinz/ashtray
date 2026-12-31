package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSmokePingWebhookFileConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	file := filepath.Join(dir, "webhooks")
	input := fmt.Sprintf(`*** General ***
datadir = %s
alert_webhook_file = webhooks
*** Database ***
step = 10
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /bin/true
*** Alerts ***
edgetrigger = yes
+ loss
type = loss
pattern = >0%%
comment = loss
*** Targets ***
probe = FPing
alerts = loss
+ site
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("https://example.test/notify?token=secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	alert := cfg.SmokeAlerts["alerts_"+smokeSourceID("site")]
	if len(alert.Webhooks) != 1 || alert.Webhooks[0].URL != "https://example.test/notify?token=secret" {
		t.Fatalf("webhook not configured: %d", len(alert.Webhooks))
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSmokePingConfig(dir, path); err == nil || strings.Contains(err.Error(), "token=secret") {
		t.Fatalf("non-private webhook file accepted or leaked: %v", err)
	}
	if _, err := LoadSmokePingSenderConfig(dir, path, nil, "agent"); err != nil {
		t.Fatalf("sender unexpectedly opened receiver webhook file: %v", err)
	}
	email := strings.Replace(input, "*** Alerts ***", "*** Alerts ***\nto = ops@example.test", 1)
	if err := os.WriteFile(path, []byte(email), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSmokePingConfig(dir, path); err == nil || !strings.Contains(err.Error(), "Alerts.from") {
		t.Fatalf("email without from accepted: %v", err)
	}
}
