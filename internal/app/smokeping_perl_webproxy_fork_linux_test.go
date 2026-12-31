//go:build linux

package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestPerlWebProxyForkRuntime(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "sender-fixture" {
			t.Errorf("unexpected user agent: %q", r.UserAgent())
		}
		calls.Add(1)
		_, _ = fmt.Fprint(w, "BLOCKED")
	}))
	defer server.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	local := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ WebProxyFilter
deny_re = LOCAL
*** Targets ***
probe = WebProxyFilter
+ local
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	wire := fmt.Sprintf(`$VAR1 = {
 '__last'=>100, 'General'=>{},
 'Database'=>{'step'=>1,'pings'=>1,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'WebProxyFilter'=>{'forks'=>2,'timeout'=>2,'deny_re'=>'BLOCKED','min_interval'=>0,'useragent'=>'sender-fixture'}},
 'Targets'=>{'probe'=>'WebProxyFilter','site'=>{'host'=>'%s','timeout'=>3}}
};`, strings.TrimPrefix(server.URL, "http://"))
	remote, err := smokeping.DecodePerlSenderConfig(wire)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", remote)
	if err != nil || len(cfg.perlForkBatches) != 1 || len(cfg.SmokeWebProxyFilterProbes) != 1 {
		t.Fatalf("WebProxyFilter fork bootstrap: %v", err)
	}
	probe := cfg.SmokeWebProxyFilterProbes[0]
	batches, _, err := bindPerlForkBatches(cfg.perlForkBatches, []probeRunner{{probe.Name, probe.Run, probe.Once}})
	if err != nil || len(batches) != 1 || batches[0].timeout != 4*time.Second {
		t.Fatalf("WebProxyFilter fork deadline: %v", err)
	}
	var result message.Message
	if err := batches[0].runCycle(context.Background(), func(_ string, msg message.Message) error {
		result = msg
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || len(result.Data) != 1 || result.Data[0]["loss"] != float64(0) {
		t.Fatalf("WebProxyFilter did not emit successful sample: %d %+v", calls.Load(), result)
	}
}
