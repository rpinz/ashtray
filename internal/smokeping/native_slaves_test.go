package smokeping

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeSlavesConfig(t *testing.T) {
	section := `*** Slaves ***
secrets = secrets
+ agent1
display_name = First
color = 112233
location = West
+ agent2
display_name = Second
color = aabbcc
`
	input := strings.Replace(minimalConfig, "*** Targets ***", section+"*** Targets ***", 1)
	input = strings.Replace(input, "probe = FPing", "probe = FPing\nslaves = agent1 agent2", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SlaveSecrets != "secrets" || !cfg.HasSlaveAssignments || cfg.Slaves["agent1"].DisplayName != "First" ||
		cfg.Slaves["agent1"].Location != "West" || cfg.Slaves["agent2"].Color != "aabbcc" {
		t.Fatalf("unexpected Slaves section: %+v", cfg.Slaves)
	}
	for _, invalid := range []string{
		strings.Replace(input, "color = 112233", "color = red", 1),
		strings.Replace(input, "display_name = First\n", "", 1),
		strings.Replace(input, "slaves = agent1 agent2", "slaves = missing", 1),
	} {
		if _, err := Parse(strings.NewReader(invalid)); err == nil {
			t.Fatal("accepted invalid or unsupported Slaves section")
		}
	}
}

func TestNativeSlaveBinaryOverrides(t *testing.T) {
	section := `*** Slaves ***
secrets = secrets
+ agent1
display_name = First
color = 112233
++ override
Probes.FPing.binary = /opt/smokeping/fping-1
Probes.DNS.binary = /opt/bin/dig
+ agent2
display_name = Second
color = aabbcc
`
	input := strings.Replace(minimalConfig, "*** Probes ***", section+"*** Probes ***", 1)
	input = strings.Replace(input, "*** Targets ***", "+ DNS\nbinary = /usr/bin/dig\n*** Targets ***", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Probes["FPing"].Binary != "/usr/bin/fping" || cfg.Slaves["agent1"].BinaryOverrides["FPing"] != "/opt/smokeping/fping-1" ||
		cfg.Slaves["agent1"].BinaryOverrides["DNS"] != "/opt/bin/dig" || len(cfg.Slaves["agent2"].BinaryOverrides) != 0 {
		t.Fatalf("unexpected overrides: %+v", cfg.Slaves)
	}

	for name, replace := range map[string]string{
		"unknown probe":       "Probes.Missing.binary = /bin/test",
		"unknown field":       "Probes.FPing.pings = 9",
		"unknown section":     "General.binary = /bin/test",
		"extra component":     "Probes.FPing.extra.binary = /bin/test",
		"missing component":   "Probes..binary = /bin/test",
		"duplicate key":       "Probes.FPing.binary = /bin/a\nProbes.FPing.binary = /bin/b",
		"duplicate section":   "Probes.FPing.binary = /bin/a\n++ override\nProbes.DNS.binary = /bin/b",
		"relative path":       "Probes.FPing.binary = bin/fping",
		"command arguments":   "Probes.FPing.binary = /bin/fping -x",
		"shell metacharacter": "Probes.FPing.binary = /bin/fping;bad",
		"nul":                 "Probes.FPing.binary = /bin/fping\x00bad",
		"dotdot":              "Probes.FPing.binary = /bin/../fping",
		"directory root":      "Probes.FPing.binary = /",
		"empty path":          "Probes.FPing.binary = ",
		"sender setting":      "location = West",
	} {
		t.Run(name, func(t *testing.T) {
			bad := strings.Replace(input, "Probes.FPing.binary = /opt/smokeping/fping-1", replace, 1)
			if _, err := Parse(strings.NewReader(bad)); err == nil {
				t.Fatal("accepted invalid override")
			}
		})
	}
	for _, probe := range []string{"AnotherDNS", "AnotherSSH", "WebProxyFilter"} {
		bad := strings.Replace(input, "*** Targets ***", "+ "+probe+"\n*** Targets ***", 1)
		bad = strings.Replace(bad, "Probes.FPing.binary", "Probes."+probe+".binary", 1)
		if _, err := Parse(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted binary override for %s", probe)
		}
	}
}

func TestReadMasterSecrets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("# comment\nagent1:secret-one\nagent2:secret:two\r\n")
	secrets, err := ReadMasterSecrets(path)
	if err != nil || string(secrets["agent1"]) != "secret-one" || string(secrets["agent2"]) != "secret:two" {
		t.Fatalf("read native secrets: %v", err)
	}
	for _, content := range []string{"agent1:\n", "agent1:spaces not allowed\n", "agent1:a\nagent1:b\n", "../agent:secret\n"} {
		write(content)
		if _, err := ReadMasterSecrets(path); err == nil {
			t.Fatal("accepted invalid secrets file")
		}
	}
	write("agent1:secret\n")
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadMasterSecrets(path); err == nil {
		t.Fatal("accepted public secrets file")
	}
	link := filepath.Join(dir, "symlink")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadMasterSecrets(link); err == nil {
		t.Fatal("followed secrets file symlink")
	}
}
