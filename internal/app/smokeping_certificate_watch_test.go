package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadSmokePingConfigTranslatesCertificateWatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "smokeping.conf")
	config := `*** General ***
datadir = /data/smokeping
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 288
*** Probes ***
+ FPing
binary = /usr/bin/fping
*** Alerts ***
to = |/bin/true
from = alerts@example.invalid
+ certificate
type = rtt
pattern = >1
comment = certificate notifications
*** Slaves ***
secrets = /data/secrets
+ agent1
display_name = Agent 1
color = 123456
*** Targets ***
probe = FPing
alerts = certificate
certificate_watch = yes
certificate_port = 9443
certificate_timeout = 1.5
certificate_warn_days = 7
certificate_interval = 3600
slaves = agent1
+ service
host = service.example
`
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeCertificateWatches) != 1 {
		t.Fatalf("translated watches: %+v", cfg.SmokeCertificateWatches)
	}
	watch := cfg.SmokeCertificateWatches[0]
	if watch.Path != "service" || watch.Host != "service.example" || watch.Port != 9443 ||
		watch.Timeout != 1500*time.Millisecond || watch.WarnBefore != 7*24*time.Hour || watch.Interval != time.Hour {
		t.Fatalf("unexpected translated watch config: %+v", watch)
	}
}

func TestSenderCertificateWebhookStaysLocalToCertificateChecks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "smokeping.conf")
	webhookFile := filepath.Join(dir, "certificate-webhooks.txt")
	if err := os.WriteFile(webhookFile, []byte("https://sender-alerts.example/hook\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(webhookFile, 0600); err != nil {
		t.Fatal(err)
	}
	config := `*** General ***
datadir = /data/smokeping
alert_webhook_file = certificate-webhooks.txt
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 288
*** Probes ***
+ FPing
binary = /usr/bin/fping
*** Alerts ***
+ certificate
type = rtt
pattern = >1
comment = certificate notifications
*** Slaves ***
secrets = /data/secrets
+ agent1
display_name = Agent 1
color = 123456
*** Targets ***
probe = FPing
alerts = certificate
certificate_watch = yes
slaves = agent1
+ service
host = sender-local.example
`
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingSenderConfig(dir, path, nil, "agent1")
	if err != nil {
		t.Fatal(err)
	}
	source := smokeSourceID("service")
	if len(cfg.SmokeCertificateWatches) != 1 || len(cfg.SmokeCertificateWebhooks) != 1 ||
		cfg.SmokeCertificateWatches[0].Host != "sender-local.example" {
		t.Fatalf("sender-local certificate configuration missing: watches=%+v webhooks=%+v",
			cfg.SmokeCertificateWatches, cfg.SmokeCertificateWebhooks)
	}
	if alert, ok := cfg.SmokeRemoteAlerts[source]; !ok || len(alert.Webhooks) != 0 {
		t.Fatalf("sender-local certificate webhook leaked into normal probe alert config: %+v", alert)
	}
	if cfg.SmokeCertificateWebhooks[0].URL != "https://sender-alerts.example/hook" {
		t.Fatalf("unexpected sender-local webhook: %+v", cfg.SmokeCertificateWebhooks)
	}
}
