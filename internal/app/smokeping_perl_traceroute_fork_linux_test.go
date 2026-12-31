//go:build linux

package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestPerlTraceroutePingForkRuntime(t *testing.T) {
	dir := t.TempDir()
	events := filepath.Join(dir, "events")
	t.Setenv("FORK_TRACE_EVENTS", events)
	binary := filepath.Join(dir, "traceroute")
	script := `#!/bin/sh
for target do :; done
echo "start $target" >> "$FORK_TRACE_EVENTS"
if [ "$target" = "127.0.0.3" ]; then sleep 0.15; fi
echo "end $target" >> "$FORK_TRACE_EVENTS"
printf '5 127.0.0.1 3.5 ms\n'
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config")
	local := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ TraceroutePing
binary = %s
*** Targets ***
probe = TraceroutePing
desthost = 127.0.0.1
+ local
host = 127.0.0.1
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	wire := `$VAR1 = {
 '__last'=>100, 'General'=>{},
 'Database'=>{'step'=>1,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'TraceroutePing'=>{'binary'=>'/remote/untrusted','forks'=>2,'timeout'=>1}},
 'Targets'=>{'probe'=>'TraceroutePing',
   'a'=>{'host'=>'127.0.0.1','desthost'=>'127.0.0.1'},
   'b'=>{'host'=>'127.0.0.1','desthost'=>'127.0.0.2'},
   'c'=>{'host'=>'127.0.0.1','desthost'=>'127.0.0.3'}}
};`
	remote, err := smokeping.DecodePerlSenderConfig(wire)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", remote)
	if err != nil || len(cfg.perlForkBatches) != 1 || cfg.SmokeTraceroutePingProbes[0].Command != binary {
		t.Fatalf("TraceroutePing fork bootstrap: %v", err)
	}
	cfg.SmokeRRD = nil
	for name := range cfg.SmokeTargets {
		cfg.ProbeOutputs[name] = []string{"vodka"}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	done := make(chan error, 1)
	go func() { done <- RunReady(ctx, listener, cfg, nil) }()
	t.Cleanup(func() { cancel(); <-done })
	client := &http.Client{Timeout: time.Second}
	address := "http://" + listener.Addr().String() + "/graph_data?targets=all&source=" + smokeSourceID("a") + ".targets"
	var text string
	for ctx.Err() == nil {
		data, _ := os.ReadFile(events)
		text = string(data)
		resp, err := client.Get(address)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if strings.Contains(text, "end 127.0.0.1\n") && graphHasZeroLoss(body, "127.0.0.1") {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	firstA := strings.Index(text, "start 127.0.0.1\n")
	if ctx.Err() != nil || firstA < 0 {
		t.Fatalf("TraceroutePing fork barrier or emission failed: %v\n%s", ctx.Err(), text)
	}
	if strings.Count(text[:firstA], "end 127.0.0.2\n") != 3 ||
		strings.Count(text[:firstA], "end 127.0.0.3\n") != 3 {
		t.Fatalf("TraceroutePing fork barrier or emission failed: %v\n%s", ctx.Err(), text)
	}
}
