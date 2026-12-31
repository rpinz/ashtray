package app

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingWebProxyFilterDistributedConfiguration(t *testing.T) {
	dir := t.TempDir()
	local := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer local.Close()
	configPath := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ WebProxyFilter
deny_re = blocked
min_interval = 0
*** Slaves ***
secrets = %s
+ agent1
display_name = Agent one
color = 123456
*** Targets ***
probe = WebProxyFilter
nomasterpoll = yes
more_hosts = %s
+ group
pings = 4
++ site
host = %s
slaves = agent1
`, filepath.Join(dir, "data"), filepath.Join(dir, "secrets"),
		strings.TrimPrefix(local.URL, "http://"), strings.TrimPrefix(local.URL, "http://"))
	if err := os.WriteFile(configPath, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}

	localConfig, err := LoadSmokePingConfig(dir, configPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(localConfig.SmokeWebProxyFilterProbes) != 0 {
		t.Fatalf("nomasterpoll target was scheduled locally: %+v", localConfig.SmokeWebProxyFilterProbes)
	}
	if len(localConfig.SmokeTargets) != 1 {
		t.Fatalf("target metadata missing: %+v", localConfig.SmokeTargets)
	}
	senderConfig, err := LoadSmokePingSenderConfig(dir, configPath, nil, "agent1")
	if err != nil {
		t.Fatal(err)
	}
	if len(senderConfig.SmokeWebProxyFilterProbes) != 1 {
		t.Fatalf("sender probe count = %d", len(senderConfig.SmokeWebProxyFilterProbes))
	}
	probe := senderConfig.SmokeWebProxyFilterProbes[0]
	if probe.Count != 4 || probe.Host != strings.TrimPrefix(local.URL, "http://") ||
		probe.Options.DenyRE == nil || len(probe.Options.MoreHosts) != 1 ||
		senderConfig.SmokeTargets[probe.Name].Host != probe.Host ||
		len(senderConfig.ProbeOutputs[probe.Name]) == 0 {
		t.Fatalf("sender probe/config integration incomplete: probe=%+v targets=%+v outputs=%+v",
			probe, senderConfig.SmokeTargets, senderConfig.ProbeOutputs)
	}
	if senderConfig.SmokeRRD["rrd_"+probe.Name].Pings != 4 {
		t.Fatalf("SmokePing RRD ping count mismatch: %+v", senderConfig.SmokeRRD["rrd_"+probe.Name])
	}
	assigned, err := LoadSmokePingSenderAssignments(dir, configPath, "agent1",
		[]smokeping.SenderAssignment{{Path: "group/site", Pings: 4}})
	if err != nil || len(assigned.SmokeWebProxyFilterProbes) != 1 || assigned.SmokeWebProxyFilterProbes[0].Count != 4 {
		t.Fatalf("automatic WebProxyFilter assignment: %+v (%v)", assigned.SmokeWebProxyFilterProbes, err)
	}
}

func TestSmokePingWebProxyFilterRRDAndHistory(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "Blocked by test firewall")
	}))
	defer web.Close()
	configPath := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ WebProxyFilter
deny_re = blocked
min_interval = 0
*** Targets ***
probe = WebProxyFilter
timeout = 1
+ site
host = %s
`, filepath.Join(dir, "data"), strings.TrimPrefix(web.URL, "http://"))
	if err := os.WriteFile(configPath, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, configPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeWebProxyFilterProbes) != 1 || cfg.SmokeWebProxyFilterProbes[0].Count != 3 {
		t.Fatalf("unexpected runtime configuration: %+v", cfg.SmokeWebProxyFilterProbes)
	}
	marker := instrumentSmokeRRD(t, &cfg, rrdtool, dir)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, listener, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("WebProxyFilter RRD update timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	filename := filepath.Join(dir, "data", "site.rrd")
	output, err := exec.Command(rrdtool, "lastupdate", filename).CombinedOutput()
	if err != nil || !strings.Contains(string(output), "uptime loss median ping1") ||
		!strings.Contains(string(output), " U 0 ") {
		t.Fatalf("WebProxyFilter RRD update: %s (%v)", output, err)
	}
	checkSmokeHistoryEndpoints(t, listener, cfg.SmokeWebProxyFilterProbes[0].Name, strings.TrimPrefix(web.URL, "http://"))
}
