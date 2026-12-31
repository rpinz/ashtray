package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSmokePingDNSTimeoutLocalAndSender(t *testing.T) {
	dir := t.TempDir()
	dig := filepath.Join(dir, "dig")
	script := `#!/bin/sh
if [ ! -f "$DIG_COUNT" ]; then
  echo first > "$DIG_COUNT"
  exec sleep 5
fi
echo ';; ->>HEADER<<- opcode: QUERY, status: NOERROR, id: 1'
echo ';; flags: qr rd ra; QUERY: 1, ANSWER: 1, AUTHORITY: 0, ADDITIONAL: 0'
echo 'Query time: 7 msec'
`
	if err := os.WriteFile(dig, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "count")
	t.Setenv("DIG_COUNT", marker)
	path := filepath.Join(dir, "config")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
*** Slaves ***
secrets = secrets
+ agent1
display_name = First
color = 112233
*** Probes ***
+ DNS
binary = %s
*** Targets ***
probe = DNS
slaves = agent1
timeout = 0.1
require_noerror = 1
require_answers = 1
+ region
++ site
host = localhost
`, filepath.Join(dir, "data"), dig)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	local, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := LoadSmokePingSenderConfig(dir, path, nil, "agent1")
	if err != nil {
		t.Fatal(err)
	}
	for name, cfg := range map[string]Config{"local": local, "sender": sender} {
		t.Run(name, func(t *testing.T) {
			if len(cfg.SmokeDNSProbes) != 1 || cfg.SmokeDNSProbes[0].Timeout != 100*time.Millisecond || !cfg.SmokeDNSProbes[0].RequireNoError || cfg.SmokeDNSProbes[0].RequireAnswers != 1 {
				t.Fatalf("DNS probes: %+v", cfg.SmokeDNSProbes)
			}
			_ = os.Remove(marker)
			start := time.Now()
			msg, err := cfg.SmokeDNSProbes[0].Once(context.Background())
			if err != nil || msg.Data[0]["loss"] != 1.0/3 || msg.Data[0]["median"] != float64(7) || time.Since(start) > 2*time.Second {
				t.Fatalf("DNS result = %#v, error = %v, duration = %s", msg, err, time.Since(start))
			}
		})
	}
}
