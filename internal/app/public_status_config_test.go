package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPublicStatusConfigAllowlist(t *testing.T) {
	cfg := maintenancePauseFixture()
	cfg.DashboardOutput = "vodka"
	cfg.SmokeMaster = &SmokeMasterConfig{Senders: []SmokeMasterSender{{Name: "agent1"}, {Name: "agent2"}}}
	cfg.SmokeSchedules = map[string]SmokeSchedule{
		smokeSourceID("site/a"): {Step: time.Minute},
		smokeSourceID("site/b"): {Step: time.Minute},
	}
	path := filepath.Join(t.TempDir(), "status.json")
	t.Setenv("ASHTRAY_PUBLIC_STATUS_CONFIG", path)
	valid := `{"targets":[{"alias":"Example","target":"site/a","loss":{"warning":5,"critical":50}},` +
		`{"alias":"Remote","target":"site/a","sender":"agent1","loss":{"warning":5,"critical":50}}]}`
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(valid)
	selections, err := loadPublicStatusConfig(cfg)
	if err != nil || len(selections) != 2 || selections[0].config.MaxAge != 3*time.Minute {
		t.Fatalf("valid configuration: %#v %v", selections, err)
	}
	for _, invalid := range []string{
		`{"targets":[]}`,
		strings.Replace(valid, `"site/a"`, `"missing"`, 1),
		strings.Replace(valid, `"agent1"`, `"agent2"`, 1),
		strings.Replace(valid, `"Remote"`, `"Example"`, 1),
		strings.Replace(valid, `"warning":5`, `"warning":55`, 1),
		strings.Replace(valid, `"target":"site/a"`, `"target":"site/a","target":"site/b"`, 1),
		strings.Replace(valid, `"alias":"Example"`, `"extra":true,"alias":"Example"`, 1),
	} {
		write(invalid)
		if _, err := loadPublicStatusConfig(cfg); err == nil {
			t.Errorf("accepted invalid configuration: %s", invalid)
		}
	}
	write(valid)
	cfg.SmokeDynamicTargets = map[string]string{"site/a": "secret"}
	if _, err := loadPublicStatusConfig(cfg); err == nil {
		t.Fatal("accepted dynamic target")
	}
}
