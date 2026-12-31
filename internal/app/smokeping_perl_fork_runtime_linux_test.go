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

func TestPerlDNSForkRuntime(t *testing.T) {
	for _, serial := range []bool{false, true} {
		t.Run(fmt.Sprint("serial=", serial), func(t *testing.T) {
			dir := t.TempDir()
			events := filepath.Join(dir, "events")
			t.Setenv("FORK_EVENTS", events)
			command := filepath.Join(dir, "dig")
			script := `#!/bin/sh
echo "start $1" >> "$FORK_EVENTS"
if [ "$1" = "@127.0.0.3" ]; then sleep 0.15; fi
echo "end $1" >> "$FORK_EVENTS"
echo ';; Query time: 1 msec'
`
			if err := os.WriteFile(command, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			mode := "yes"
			if serial {
				mode = "no"
			}
			configPath := filepath.Join(dir, "config")
			config := fmt.Sprintf(`*** General ***
datadir = %s
concurrentprobes = %s
*** Database ***
step = 1
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ DNS
binary = %s
*** Targets ***
probe = DNS
+ local
host = localhost
`, filepath.Join(dir, "data"), mode, command)
			if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			remote := fmt.Sprintf(`$VAR1 = {
 '__last'=>100, 'General'=>{'concurrentprobes'=>'%s'},
 'Database'=>{'step'=>1,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'DNS'=>{'binary'=>'/remote/untrusted','forks'=>2,'timeout'=>1}},
 'Targets'=>{'probe'=>'DNS','a'=>{'host'=>'127.0.0.1'},
   'b'=>{'host'=>'127.0.0.2'},'c'=>{'host'=>'127.0.0.3'}}
};`, mode)
			decoded, err := smokeping.DecodePerlSenderConfig(remote)
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadSmokePingPerlSenderConfiguration(dir, configPath, "agent", decoded)
			if err != nil || len(cfg.perlForkBatches) != 1 || cfg.SmokeDNSProbes[0].Command != command {
				t.Fatalf("fork bootstrap: %v", err)
			}
			cfg.SmokeRRD = nil
			for name := range cfg.SmokeTargets {
				cfg.ProbeOutputs[name] = []string{"vodka"}
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			done := make(chan error, 1)
			go func() { done <- RunReady(ctx, listener, cfg, nil) }()
			t.Cleanup(func() { cancel(); <-done })
			client := &http.Client{Timeout: time.Second}
			address := "http://" + listener.Addr().String() + "/targets?source=" + smokeSourceID("a") + ".targets"
			var text string
			for ctx.Err() == nil {
				data, _ := os.ReadFile(events)
				text = string(data)
				resp, err := client.Get(address)
				if err == nil {
					body, _ := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if strings.Count(text, "end @127.0.0.1\n") >= 3 && strings.Contains(string(body), "127.0.0.1") {
						break
					}
				}
				time.Sleep(25 * time.Millisecond)
			}
			firstA := strings.Index(text, "start @127.0.0.1\n")
			lastB := strings.LastIndex(text, "end @127.0.0.2\n")
			lastC := strings.LastIndex(text, "end @127.0.0.3\n")
			if ctx.Err() != nil || firstA < 0 || lastB < 0 || lastC < 0 || lastB > firstA || lastC > firstA {
				t.Fatalf("fork batch barrier or emission failed: %v\n%s", ctx.Err(), text)
			}
		})
	}
}

func TestPerlDNSForkTimeoutOmitsResultAndKillsDescendant(t *testing.T) {
	dir := t.TempDir()
	marker, ready := filepath.Join(dir, "markers"), filepath.Join(dir, "ready")
	t.Setenv("FORK_MARKERS", marker)
	t.Setenv("FORK_READY", ready)
	command := filepath.Join(dir, "dig")
	script := `#!/bin/sh
if [ "$1" != "@127.0.0.1" ]; then
  echo ';; Query time: 1 msec'
  exit 0
fi
sh -c 'trap "echo child >> \"$FORK_MARKERS\"; exit 0" TERM; echo ready > "$FORK_READY"; while :; do sleep 0.05; done' &
child=$!
trap 'wait "$child"; echo parent >> "$FORK_MARKERS"; exit 0' TERM
wait "$child"
`
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config")
	local := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ DNS
binary = %s
*** Targets ***
probe = DNS
+ local
host = localhost
`, filepath.Join(dir, "data"), command)
	if err := os.WriteFile(path, []byte(local), 0600); err != nil {
		t.Fatal(err)
	}
	wire := `$VAR1 = {
 '__last'=>100, 'General'=>{},
 'Database'=>{'step'=>10,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'DNS'=>{'binary'=>'/remote/untrusted','forks'=>2,'timeout'=>0}},
 'Targets'=>{'probe'=>'DNS','slow'=>{'host'=>'127.0.0.1'},'fast'=>{'host'=>'127.0.0.2'}}
};`
	remote, err := smokeping.DecodePerlSenderConfig(wire)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", remote)
	if err != nil {
		t.Fatal(err)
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
	base := "http://" + listener.Addr().String() + "/targets?source="
	fastURL := base + smokeSourceID("fast") + ".targets"
	slowURL := base + smokeSourceID("slow") + ".targets"
	var fastBody string
	for ctx.Err() == nil {
		resp, err := client.Get(fastURL)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			fastBody = string(body)
			if strings.Contains(fastBody, "127.0.0.2") {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Fatalf("fast target was not emitted: %s", fastBody)
	}
	resp, err := client.Get(slowURL)
	if err != nil {
		t.Fatal(err)
	}
	slowBody, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || strings.Contains(string(slowBody), "127.0.0.1") {
		t.Fatalf("timed-out target was emitted: %s %v", slowBody, err)
	}
	data, err := os.ReadFile(marker)
	if err != nil || !strings.Contains(string(data), "child\n") || !strings.Contains(string(data), "parent\n") {
		t.Fatalf("timed-out subprocess group did not terminate: %q, %v", data, err)
	}
}
