package smokeping

import (
	"strings"
	"testing"
)

func TestLegacyGeneralPresentationWarnings(t *testing.T) {
	input := strings.Replace(minimalConfig, "piddir = /run/smokeping", `owner = Monitoring Team
contact = ops@example.com
imgcache = /var/cache/smokeping
imgurl = cache
cgiurl = https://example.com/smokeping.cgi
pagedir = /var/www/smokeping`, 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"owner", "contact", "imgcache", "imgurl", "cgiurl", "pagedir"} {
		found := false
		for _, warning := range cfg.Warnings {
			if strings.Contains(warning, "General."+key+" ") {
				found = true
			}
		}
		if !found {
			t.Errorf("missing warning for %s", key)
		}
	}
}
