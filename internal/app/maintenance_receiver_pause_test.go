package app

import (
	"crypto/tls"
	"os"
	"path/filepath"
	"testing"

	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestCoordinatedMaintenanceRequiresSchedule(t *testing.T) {
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", "")
	if err := os.Unsetenv("ASHTRAY_MAINTENANCE_FILE"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_COORDINATED_RECEIVER_MAINTENANCE", "1")
	if _, err := LoadLocalMaintenancePauseFromEnvironment(Config{SmokeMaster: &SmokeMasterConfig{}}); err == nil {
		t.Fatal("receiver accepted coordinated mode without a schedule")
	}
	t.Setenv("ASHTRAY_COORDINATED_SENDER_MAINTENANCE", "1")
	if _, err := LoadLocalMaintenancePauseFromEnvironment(Config{SmokeSlave: &smokeping.SlaveConfig{}}); err == nil {
		t.Fatal("sender accepted coordinated mode without a schedule")
	}
}

func TestCoordinatedReceiverRejectsUnsupportedModes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "schedule")
	if err := os.WriteFile(path, []byte(maintenancePauseDocument("pause-measurements", `["site/a"]`, `["agent1"]`)), 0600); err != nil {
		t.Fatal(err)
	}
	source := smokeSourceID("site/a")
	makeConfig := func() Config {
		cfg := maintenanceTestConfig()
		cfg.RuntimeDir = dir
		cfg.SmokeTargets = map[string]smokeping.SlaveTarget{source: {Path: "site/a", Host: "host", Pings: 1}}
		cfg.SmokeMaster = &SmokeMasterConfig{TLS: &tls.Config{}, Senders: []SmokeMasterSender{{Name: "agent1"}}}
		return cfg
	}
	pause, err := loadCoordinatedReceiverMaintenance(path, makeConfig())
	if err != nil {
		t.Fatal(err)
	}
	status := pause.StatusAt(pause.receiverCoord.config.Start)
	if len(status.Targets) != 1 || status.Targets[0].Sender != "agent1" || !status.Targets[0].Active {
		t.Fatalf("receiver status omitted scheduled sender: %+v", status)
	}
	for _, tc := range []struct {
		name string
		edit func(*Config)
	}{
		{"plaintext", func(c *Config) { c.SmokeMaster.TLS = nil }},
		{"other sender", func(c *Config) { c.SmokeMaster.Senders[0].Name = "agent2" }},
		{"multiple senders", func(c *Config) {
			c.SmokeMaster.Senders = append(c.SmokeMaster.Senders, SmokeMasterSender{Name: "agent2"})
		}},
		{"remote alert", func(c *Config) { c.SmokeRemoteAlerts = map[string]smokeping.AlertOutputConfig{source: {}} }},
		{"local alert", func(c *Config) { c.SmokeAlerts = map[string]smokeping.AlertOutputConfig{source: {}} }},
		{"freshness alert", func(c *Config) { c.SmokeSenderSilenceAlert = &smokeping.SenderFreshnessAlertConfig{} }},
		{"watch", func(c *Config) { c.SmokeCertificateWatches = []smokeping.CertificateWatchTarget{{Path: "site/a"}} }},
		{"raw log", func(c *Config) { c.SmokeRemoteRawLogs = map[string]smokeping.RawLogConfig{source: {}} }},
		{"local probe", func(c *Config) { c.Probes = []fping.Probe{{Name: source}} }},
		{"extra target", func(c *Config) { c.SmokeTargets["other"] = smokeping.SlaveTarget{Path: "other"} }},
		{"incorrect assignment", func(c *Config) { c.SmokeTargetSlaves[source] = []string{"agent2"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := makeConfig()
			tc.edit(&cfg)
			if _, err := loadCoordinatedReceiverMaintenance(path, cfg); err == nil {
				t.Fatal("accepted unsupported receiver")
			}
		})
	}
}
