//go:build linux

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestPerlLocalEchoPingForkRuntime(t *testing.T) {
	for _, tc := range []struct{ family, local, remote, want string }{
		{"EchoPingHttp", "url = http://local.invalid/private", "'url'=>'http://remote.invalid/private'", "http://local.invalid/private"},
		{"EchoPingHttps", "url = http://local.invalid/private", "'url'=>'http://remote.invalid/private'", "http://local.invalid/private"},
		{"EchoPingIcp", "url = http://local.invalid/private", "'url'=>'http://remote.invalid/private'", "http://local.invalid/private"},
		{"EchoPingPlugin", "plugin = local-plugin", "'plugin'=>'remote-plugin'", "local-plugin"},
		{"EchoPingDNS", "dns_request = local.example", "'dns_request'=>'remote.example'", "local.example"},
		{"EchoPingLDAP", "ldap_request = local-filter", "'ldap_request'=>'remote-filter'", "local-filter"},
		{"EchoPingWhois", "whois_request = local.example", "'whois_request'=>'remote.example'", "local.example"},
	} {
		t.Run(tc.family, func(t *testing.T) {
			family := tc.family
			dir := t.TempDir()
			args := filepath.Join(dir, "args")
			t.Setenv("FORK_ECHO_ARGS", args)
			binary := filepath.Join(dir, "echoping")
			if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" > \"$FORK_ECHO_ARGS\"\nprintf 'Elapsed time: 0.009 seconds\\n'\n"), 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "config")
			local := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ %s
binary = %s
*** Targets ***
probe = %s
+ site
host = localhost
timeout = 1.25
%s
`, filepath.Join(dir, "data"), family, binary, family, tc.local)
			if err := os.WriteFile(path, []byte(local), 0600); err != nil {
				t.Fatal(err)
			}
			wire := fmt.Sprintf(`$VAR1 = {
 '__last'=>100, 'General'=>{}, 'Database'=>{'step'=>1,'pings'=>1,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'%s'=>{'binary'=>'/remote/echo','forks'=>2,'timeout'=>9}},
 'Targets'=>{'probe'=>'%s','site'=>{'host'=>'127.0.0.1','timeout'=>8,%s}}
};`, family, family, tc.remote)
			remote, err := smokeping.DecodePerlSenderConfig(wire)
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", remote)
			if err != nil || len(cfg.SmokeEchoPingProbes) != 1 {
				t.Fatalf("local EchoPing bootstrap: %v", err)
			}
			probe := cfg.SmokeEchoPingProbes[0]
			batches, _, err := bindPerlForkBatches(cfg.perlForkBatches, []probeRunner{{probe.Name, probe.Run, probe.Once}})
			if err != nil || len(batches) != 1 || batches[0].timeout != 2250*time.Millisecond {
				t.Fatalf("local EchoPing deadline: %+v %v", batches, err)
			}
			measured := false
			if err := batches[0].runCycle(context.Background(), func(_ string, msg message.Message) error {
				measured = len(msg.Data) == 1 && msg.Data[0]["median"] == float64(9)
				return nil
			}); err != nil || !measured {
				t.Fatalf("unexpected measurement: %v", err)
			}
			data, err := os.ReadFile(args)
			if err != nil || !strings.Contains(string(data), "-t 1.25") ||
				!strings.Contains(string(data), tc.want) || strings.Contains(string(data), "remote") {
				t.Fatalf("incorrect local EchoPing arguments: %s (%v)", data, err)
			}
			bad := remote
			bad.ForkControls = map[string]smokeping.PerlForkControl{family: {Forks: 2, TimeoutSeconds: 1}}
			if _, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", bad); err == nil {
				t.Fatal("accepted receiver-controlled fork timeout")
			}
			bad = remote
			bad.ForkTargetTimeouts = map[string]time.Duration{"site": time.Second}
			if _, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", bad); err == nil {
				t.Fatal("accepted receiver-controlled target timeout")
			}
			if err := os.WriteFile(path, []byte(strings.Replace(local, "timeout = 1.25", "timeout = 0", 1)), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", remote); err == nil {
				t.Fatal("accepted unlimited sender-local fork timeout")
			}
		})
	}
}
