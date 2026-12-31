package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSmokePingEchoPingVariantsConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	for _, mode := range []string{"EchoPingChargen", "EchoPingDiscard", "EchoPingHttp", "EchoPingHttps", "EchoPingIcp", "EchoPingSmtp", "EchoPingPlugin", "EchoPingDNS", "EchoPingLDAP", "EchoPingWhois"} {
		t.Run(mode, func(t *testing.T) {
			options := ""
			switch mode {
			case "EchoPingIcp":
				options = "url = http://example.org/"
			case "EchoPingPlugin":
				options = "plugin = random"
			case "EchoPingDNS":
				options = "dns_request = example.org"
			case "EchoPingWhois":
				options = "whois_request = example.org"
			}
			config := fmt.Sprintf(`*** General ***
datadir = /tmp/data
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ %s
*** Targets ***
probe = %s
%s
+ site
host = localhost
`, mode, mode, options)
			if err := os.WriteFile(path, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadSmokePingConfig(dir, path)
			if err != nil || len(cfg.SmokeEchoPingProbes) != 1 || cfg.SmokeEchoPingProbes[0].Options.Mode != mode {
				t.Fatalf("incorrect runtime probe: %+v %v", cfg.SmokeEchoPingProbes, err)
			}
		})
	}
}
