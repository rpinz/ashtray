package smokeping

import (
	"strings"
	"testing"
)

const alertSection = `*** Alerts ***
to = |/bin/true
from = alerts@example.net
edgetrigger = yes
+ packetloss
type = loss
pattern = ==0%,>20%
comment = loss detected
+ offline
type = rtt
pattern = ==S,==U
comment = offline at startup
edgetrigger = no
`

func TestParseAlertConfigInheritance(t *testing.T) {
	config := strings.Replace(minimalConfig, "*** Targets ***", alertSection+"*** Targets ***", 1)
	config = strings.Replace(config, "probe = FPing", "probe = FPing\nalerts = packetloss\nalertee = |/bin/false", 1)
	config = strings.Replace(config, "+ site2", "+ site2\nalerts = offline", 1)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Alerts) != 2 || !cfg.Alerts["packetloss"].EdgeTrigger || cfg.Alerts["offline"].EdgeTrigger ||
		len(cfg.AlertRecipients) != 1 || cfg.AlertRecipients[0].Command != "/bin/true" ||
		len(cfg.Targets[0].Alerts) != 1 || cfg.Targets[0].Alerts[0] != "packetloss" ||
		len(cfg.Targets[0].Recipients) != 1 || cfg.Targets[0].Recipients[0].Command != "/bin/false" ||
		cfg.Targets[2].Alerts[0] != "offline" {
		t.Fatalf("unexpected alert configuration: %#v", cfg)
	}
}

func TestRejectUnsupportedAlertConfig(t *testing.T) {
	base := strings.Replace(minimalConfig, "*** Targets ***", alertSection+"*** Targets ***", 1)
	base = strings.Replace(base, "probe = FPing", "probe = FPing\nalerts = packetloss", 1)
	for _, config := range []string{
		strings.Replace(base, "|/bin/true", "snpp:pager", 1),
		strings.Replace(base, "==0%,>20%", ">0%,*65*,>0%", 1),
		strings.Replace(base, "alerts = packetloss", "alerts = missing", 1),
		strings.Replace(base, "type = loss", "type = matcher", 1),
		strings.Replace(base, "comment = loss detected", "comment = loss detected\npriority = 0", 1),
		strings.Replace(base, "edgetrigger = yes", "edgetrigger = maybe", 1),
		strings.Replace(base, "alerts@example.net", "-f@example.net", 1),
		strings.Replace(base, "|/bin/true", "-f@example.net", 1),
	} {
		if _, err := Parse(strings.NewReader(config)); err == nil {
			t.Errorf("accepted unsupported alert config:\n%s", config)
		}
	}
}
