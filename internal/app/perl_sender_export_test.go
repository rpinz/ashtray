package app

import (
	"crypto/tls"
	"os"
	"path/filepath"
	"testing"
)

func TestPerlSenderExportConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "export.json")
	t.Setenv("ASHTRAY_PERL_SENDER_EXPORT_CONFIG", path)
	valid := `{"senders":[{"name":"agent1","generation":1,"datadir":"/var/lib/smokeping","binary":"/usr/bin/fping"}]}`
	cfg := Config{SmokeHasSlaveAssignments: true, SmokeMaster: &SmokeMasterConfig{
		TLS: &tls.Config{}, Senders: []SmokeMasterSender{{Name: "agent1"}, {Name: "agent2"}},
	}}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(valid)
	exports, err := loadPerlSenderExports(cfg)
	if err != nil || len(exports) != 1 || exports["agent1"] == nil ||
		exports["agent1"].Binary != "/usr/bin/fping" || exports["agent1"].Generation != 1 {
		t.Fatalf("unexpected exports: %#v, %v", exports, err)
	}
	for _, content := range []string{
		`{"senders":[]}`,
		`{"senders":[{"name":"unknown","generation":1,"datadir":"/var/lib/smokeping","binary":"/usr/bin/fping"}]}`,
		`{"senders":[{"name":"agent1","generation":0,"datadir":"/var/lib/smokeping","binary":"/usr/bin/fping"}]}`,
		`{"senders":[{"name":"agent1","generation":1,"datadir":"relative","binary":"/usr/bin/fping"}]}`,
		`{"senders":[{"name":"agent1","generation":1,"datadir":"/var/lib/smokeping","binary":"/usr/../bin/fping"}]}`,
		`{"senders":[{"name":"agent1","name":"agent2","generation":1,"datadir":"/var/lib/smokeping","binary":"/usr/bin/fping"}]}`,
		`{"senders":[{"name":"agent1","Name":"agent2","generation":1,"datadir":"/var/lib/smokeping","binary":"/usr/bin/fping"}]}`,
		`{"senders":[{"name":"agent1","generation":1,"datadir":"/var/lib/smokeping","binary":"/usr/bin/fping","other":true}]}`,
		`{"senders":[{"name":"agent1","generation":1,"datadir":"/var/lib/smokeping","binary":"/usr/bin/fping"},{"name":"agent1","generation":2,"datadir":"/tmp","binary":"/bin/fping"}]}`,
		valid + `{}`,
	} {
		write(content)
		if _, err := loadPerlSenderExports(cfg); err == nil {
			t.Errorf("accepted invalid export config %s", content)
		}
	}
	write(valid)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPerlSenderExports(cfg); err == nil {
		t.Error("accepted a non-private export config")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	withoutTLS := cfg
	withoutTLS.SmokeMaster = &SmokeMasterConfig{Senders: cfg.SmokeMaster.Senders}
	if _, err := loadPerlSenderExports(withoutTLS); err == nil {
		t.Error("accepted export without receiver TLS")
	}
	withoutAssignments := cfg
	withoutAssignments.SmokeHasSlaveAssignments = false
	if _, err := loadPerlSenderExports(withoutAssignments); err == nil {
		t.Error("accepted export without explicit sender assignments")
	}
}
