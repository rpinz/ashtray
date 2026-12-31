package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingSenderBinaryOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	config := `*** General ***
datadir = /data/smokeping
*** Database ***
step = 300
pings = 5
AVERAGE 0.5 1 288
*** Slaves ***
secrets = secrets
+ agent1
display_name = First
color = 112233
++ override
Probes.FPing.binary = /sender/fping
Probes.DNS.binary = /sender/dig
+ agent2
display_name = Second
color = aabbcc
*** Probes ***
+ FPing
binary = /master/fping
pings = 7
+ DNS
binary = /master/dig
*** Targets ***
probe = FPing
slaves = agent1 agent2
+ common
host = localhost
+ remote
host = localhost
nomasterpoll = yes
+ dns
probe = DNS
host = localhost
lookup = example.com
pings = 3
+ agent1only
host = localhost
slaves = agent1
`
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	local, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	first, err := LoadSmokePingSenderConfig(dir, path, nil, "agent1")
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadSmokePingSenderConfig(dir, path, nil, "agent2")
	if err != nil {
		t.Fatal(err)
	}
	if len(local.Probes) != 2 || len(first.Probes) != 3 || len(second.Probes) != 2 {
		t.Fatalf("local/agent1/agent2 probes: %d/%d/%d", len(local.Probes), len(first.Probes), len(second.Probes))
	}
	for _, cfg := range []struct {
		name    string
		cfg     Config
		fp, dns string
	}{
		{"local", local, "/master/fping", "/master/dig"},
		{"agent1", first, "/sender/fping", "/sender/dig"},
		{"agent2", second, "/master/fping", "/master/dig"},
	} {
		for _, probe := range cfg.cfg.Probes {
			if probe.Command != cfg.fp {
				t.Errorf("%s FPing command: %s", cfg.name, probe.Command)
			}
		}
		if len(cfg.cfg.SmokeDNSProbes) != 1 || cfg.cfg.SmokeDNSProbes[0].Command != cfg.dns {
			t.Errorf("%s DNS probes: %+v", cfg.name, cfg.cfg.SmokeDNSProbes)
		}
	}
	for _, target := range []string{"common", "remote", "dns"} {
		id := smokeSourceID(target)
		if !reflect.DeepEqual(local.SmokeTargets[id], first.SmokeTargets[id]) ||
			!reflect.DeepEqual(local.SmokeTargets[id], second.SmokeTargets[id]) ||
			!reflect.DeepEqual(local.SmokeRRD["rrd_"+id], first.SmokeRRD["rrd_"+id]) ||
			!reflect.DeepEqual(local.SmokeRRD["rrd_"+id], second.SmokeRRD["rrd_"+id]) {
			t.Errorf("target %s metadata or RRD differs", target)
		}
	}
	if first.SmokeTargets[smokeSourceID("common")].Pings != 7 || first.SmokeTargets[smokeSourceID("dns")].Pings != 3 {
		t.Fatal("target-specific pings lost")
	}
	if _, ok := second.SmokeTargets[smokeSourceID("agent1only")]; ok {
		t.Fatal("unassigned target selected")
	}
	if _, err := LoadSmokePingSenderConfig(dir, path, []string{"/agent1only"}, "agent2"); err == nil {
		t.Fatal("selected unassigned filtered target")
	}
	if err := Run(context.Background(), nil, first); err == nil || !strings.Contains(err.Error(), "/sender/fping") {
		t.Fatalf("sender override must be checked as executable at startup: %v", err)
	}
	t.Run("non-executable", func(t *testing.T) {
		nonExecutable := filepath.Join(dir, "not-executable")
		if err := os.WriteFile(nonExecutable, []byte("not executable"), 0600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(nonExecutable)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0111 != 0 {
			t.Skip("filesystem does not preserve non-executable permissions")
		}
		if err := os.WriteFile(path, []byte(strings.Replace(config, "/sender/fping", nonExecutable, 1)), 0600); err != nil {
			t.Fatal(err)
		}
		first, err := LoadSmokePingSenderConfig(dir, path, nil, "agent1")
		if err != nil {
			t.Fatal(err)
		}
		if err := Run(context.Background(), nil, first); err == nil || !strings.Contains(err.Error(), nonExecutable) {
			t.Fatalf("non-executable override must fail preflight: %v", err)
		}
	})
}

func TestSmokePingSenderRemoteFPingBinaryOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	config := `*** General ***
datadir = /data/smokeping
*** Database ***
step = 300
pings = 5
AVERAGE 0.5 1 288
*** Probes ***
+ RemoteFPing
binary = /master/ssh
rbinary = /remote/fping
rhost = probe.example.net
*** Slaves ***
secrets = secrets
+ agent1
display_name = First
color = 112233
++ override
Probes.RemoteFPing.binary = /sender/ssh
*** Targets ***
probe = RemoteFPing
slaves = agent1
+ remote
host = localhost
`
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
	if len(local.Probes) != 1 || len(sender.Probes) != 1 ||
		local.Probes[0].Command != "/master/ssh" || sender.Probes[0].Command != "/sender/ssh" ||
		!reflect.DeepEqual(local.Probes[0].CommandArgs, []string{"probe.example.net", "/remote/fping"}) ||
		!reflect.DeepEqual(sender.Probes[0].CommandArgs, local.Probes[0].CommandArgs) {
		t.Fatalf("unexpected local/sender RemoteFPing config: %+v / %+v", local.Probes, sender.Probes)
	}
}

func TestSmokePingSenderScheduleOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	config := `*** General ***
datadir = /data/smokeping
offset = 0%
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /master/fping
*** Slaves ***
secrets = secrets
+ agent1
display_name = First
color = 112233
++ override
Probes.FPing.offset = 50%
Probes.FPing.step = 20
+ agent2
display_name = Second
color = aabbcc
*** Targets ***
probe = FPing
slaves = agent1 agent2
+ site
host = localhost
`
	writeConfig := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig(config)
	master, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	first, err := LoadSmokePingSenderConfig(dir, path, nil, "agent1")
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadSmokePingSenderConfig(dir, path, nil, "agent2")
	if err != nil {
		t.Fatal(err)
	}
	id := smokeSourceID("site")
	if master.SmokeSchedules[id].Offset != 0 || first.SmokeSchedules[id].Step != 20*time.Second ||
		first.SmokeSchedules[id].Offset != 10*time.Second || second.SmokeSchedules[id].Offset != 0 {
		t.Fatalf("unexpected local or sender schedules: %+v %+v %+v", master.SmokeSchedules, first.SmokeSchedules, second.SmokeSchedules)
	}
	firstWire := smokeSenderProbeConfig(master, id, "agent1")
	secondWire := smokeSenderProbeConfig(master, id, "agent2")
	if firstWire == nil || secondWire == nil || firstWire.Offset != "50%" || firstWire.Step != 20 ||
		secondWire.Offset != "0%" || secondWire.Step != 10 || master.SmokeSenderConfigs[id].Offset != "0%" ||
		master.SmokeSenderConfigs[id].Step != 10 || master.SmokeRRD["rrd_"+id].Step != 10 {
		t.Fatalf("sender offsets or master settings changed: %+v %+v", firstWire, secondWire)
	}
	assigned, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{{
		Path: "site", Pings: 3, Config: firstWire,
	}})
	if err != nil || assigned.SmokeSchedules[id].Offset != 10*time.Second || assigned.SmokeSchedules[id].Step != 20*time.Second ||
		len(assigned.Probes) != 1 || assigned.Probes[0].Command != "/master/fping" {
		t.Fatalf("sender bootstrap ignored offset or local binary: %+v, %v", assigned.SmokeSchedules, err)
	}
	writeConfig(strings.Replace(config, "Probes.FPing.step = 20", "Probes.FPing.step = 21", 1))
	slow, err := LoadSmokePingConfig(dir, path)
	if err != nil || !strings.Contains(strings.Join(slow.Warnings, "\n"), "exceeds the receiver RRD heartbeat") {
		t.Fatalf("missing slow-sender heartbeat warning: %v; warnings: %v", err, slow.Warnings)
	}
	writeConfig(strings.Replace(config, "offset = 0%", "offset = 0%\nconcurrentprobes = no", 1))
	serial, err := LoadSmokePingConfig(dir, path)
	if err != nil || serial.SmokeSerialSchedule == nil || serial.SmokeSerialSchedule.Offset != 0 ||
		smokeSenderProbeConfig(serial, id, "agent1").Offset != "0%" || smokeSenderProbeConfig(serial, id, "agent1").Step != 10 ||
		!strings.Contains(strings.Join(serial.Warnings, "\n"), "sender agent1 offset override") ||
		!strings.Contains(strings.Join(serial.Warnings, "\n"), "sender agent1 step override") {
		t.Fatalf("serial schedule did not ignore and report sender override: %+v, %v", serial.SmokeSerialSchedule, err)
	}
	for _, invalid := range []string{
		strings.Replace(config, "Probes.FPing.offset = 50%", "Probes.FPing.offset = invalid", 1),
		strings.Replace(config, "Probes.FPing.offset = 50%", "Probes.Unknown.offset = 50%", 1),
		strings.Replace(config, "Probes.FPing.offset = 50%", "Probes.FPing.offset = 50%\nProbes.FPing.offset = 10%", 1),
		strings.Replace(config, "Probes.FPing.step = 20", "Probes.FPing.step = 0", 1),
		strings.Replace(config, "Probes.FPing.step = 20", "Probes.FPing.step = 1073741824", 1),
		strings.Replace(config, "Probes.FPing.step = 20", "Probes.Unknown.step = 20", 1),
		strings.Replace(config, "Probes.FPing.step = 20", "Probes.FPing.step = 20\nProbes.FPing.step = 10", 1),
		strings.Replace(config, "Probes.FPing.offset = 50%", "Probes.FPing.pings = 5", 1),
	} {
		writeConfig(invalid)
		if _, err := LoadSmokePingConfig(dir, path); err == nil {
			t.Fatal("accepted invalid or unsupported sender override")
		}
	}
}

func TestSmokePingSenderRunsBinaryOverride(t *testing.T) {
	dir := t.TempDir()
	binary, configPath, secret := filepath.Join(dir, "fping"), filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf 'localhost : 11 22 33\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`*** General ***
	datadir = %s
	*** Database ***
	step = 10
	pings = 3
	AVERAGE 0.5 1 100
	*** Probes ***
	+ FPing
	binary = /missing/master-fping
	*** Slaves ***
	secrets = %s
	+ agent1
	display_name = Agent
	color = 112233
	++ override
	Probes.FPing.binary = %s
	*** Targets ***
	probe = FPing
	slaves = agent1
	+ site
	host = localhost
	`, filepath.Join(dir, "data"), secret, binary)
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	received := make(chan string, 1)
	master := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		received <- r.FormValue("data")
		_, _ = w.Write([]byte("OK"))
	}))
	defer master.Close()
	cfg, err := LoadSmokePingSenderConfig(dir, configPath, nil, "agent1")
	if err != nil {
		t.Fatal(err)
	}
	cfg.SmokeSlave = &smokeping.SlaveConfig{MasterURL: master.URL, SlaveName: "agent1", SecretFile: secret, CacheDir: dir, Targets: cfg.SmokeTargets, AllowProtocol2HTTP: true}
	cfg.SmokeRRD, cfg.DashboardOutput = nil, ""
	cfg.ProbeOutputs[smokeSourceID("site")] = []string{"smoke_slave"}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, nil, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	select {
	case data := <-received:
		if !strings.HasSuffix(data, "\tU:0:0.022:0.011:0.022:0.033") {
			t.Fatalf("sender submitted unexpected override results: %q", data)
		}
	case err := <-done:
		done <- err
		t.Fatalf("sender stopped: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("sender did not submit override results")
	}
}
