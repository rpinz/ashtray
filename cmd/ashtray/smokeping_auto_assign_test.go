package main

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/app"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestLocalAssignmentsIgnoreRemoteSettingsAndOrder(t *testing.T) {
	first := []smokeping.SenderAssignment{
		{Path: "z", Pings: 2, Config: &smokeping.SenderProbeConfig{Host: "remote"}},
		{Path: "a", Pings: 1},
	}
	second := []smokeping.SenderAssignment{
		{Path: "a", Pings: 1, Config: &smokeping.SenderProbeConfig{Probe: "DNS"}},
		{Path: "z", Pings: 2},
	}
	if !reflect.DeepEqual(localAssignments(first), localAssignments(second)) {
		t.Fatal("receiver probe settings or order changed the local allowlist")
	}
	second[1].Pings = 3
	if reflect.DeepEqual(localAssignments(first), localAssignments(second)) {
		t.Fatal("ping count change was ignored")
	}
}

func TestAutoAssignRefreshUsesLocalConfigAndRetainsQueue(t *testing.T) {
	dir := t.TempDir()
	binary, local, secret := filepath.Join(dir, "fping"), filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ first
host = localhost
+ second
host = localhost
`, filepath.Join(dir, "data"), binary)
	for path, data := range map[string]string{
		binary: "#!/bin/sh\nprintf 'localhost : 5\\n' >&2\n", local: text, secret: "secret\n",
	} {
		mode := os.FileMode(0600)
		if path == binary {
			mode = 0700
		}
		if err := os.WriteFile(path, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	var blocked atomic.Bool
	blocked.Store(true)
	received := make(chan string, 100)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		select {
		case received <- r.FormValue("data"):
		default:
		}
		if blocked.Load() {
			http.Error(w, "offline", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "OK")
	}))
	defer server.Close()
	first := []smokeping.SenderAssignment{{Path: "first", Pings: 1}}
	second := []smokeping.SenderAssignment{{Path: "second", Pings: 1, Config: &smokeping.SenderProbeConfig{
		Host: "remote.invalid", Probe: "DNS", Step: 123,
	}}}
	cfg, err := app.LoadSmokePingSenderAssignments(dir, local, "agent1", first)
	if err != nil {
		t.Fatal(err)
	}
	configureLegacySmokeSender(&cfg, server.URL, "agent1", secret)
	var changed atomic.Bool
	refreshes := make(chan struct{}, 20)
	fetch := func(context.Context) ([]smokeping.SenderAssignment, error) {
		if changed.Load() {
			select {
			case refreshes <- struct{}{}:
			default:
			}
			return second, nil
		}
		return first, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runAutoAssignSender(ctx, cfg, first, local, "agent1", 100*time.Millisecond, fetch, nil)
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("sender stopped: %v", err)
		}
	}()
	select {
	case data := <-received:
		if !strings.HasPrefix(data, "/first\t") {
			t.Fatalf("unexpected first sample %q", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first target did not submit")
	}
	changed.Store(true)
	for i := 0; i < 3; i++ {
		select {
		case <-refreshes:
		case <-time.After(5 * time.Second):
			t.Fatal("assignments were not refreshed")
		}
	}
	select {
	case data := <-received:
		if strings.HasPrefix(data, "/second\t") {
			t.Fatalf("replaced target while old results were queued: %q", data)
		}
	default:
	}
	blocked.Store(false)
	deadline := time.After(8 * time.Second)
	for {
		select {
		case data := <-received:
			if strings.HasPrefix(data, "/second\t") && strings.Contains(data, ":0.005") {
				return
			}
		case <-deadline:
			t.Fatal("local second target did not submit after queue drained")
		}
	}
}

func TestSmokePingAutoAssignDaemon(t *testing.T) {
	testSmokePingAutomaticDaemon(t, false, "FPing")
}

func TestSmokePingAutoConfigDaemon(t *testing.T) {
	testSmokePingAutomaticDaemon(t, true, "FPing")
}

func TestSmokePingAutoAssignLocalHTTPDaemon(t *testing.T) {
	testSmokePingAutomaticDaemon(t, false, "EchoPingHttp")
}

func testSmokePingAutomaticDaemon(t *testing.T, autoConfig bool, probe string) {
	t.Helper()
	dir := t.TempDir()
	binary := filepath.Join(dir, "ashtray")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, output)
	}
	ping, configPath, secretPath := filepath.Join(dir, "fping"), filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	targetOptions := ""
	script := "#!/bin/sh\nprintf 'localhost : 5\\n' >&2\n"
	var probeConfig *smokeping.SenderProbeConfig
	if probe == "FPing" {
		probeConfig = &smokeping.SenderProbeConfig{Host: "localhost", Probe: "FPing", Step: 10, MinIntervalMillis: 10}
	} else if probe == "EchoPingHttp" {
		targetOptions = "url = /locally-configured\n"
		script = "#!/bin/sh\ncase \"$*\" in *'/locally-configured'*) printf 'Elapsed time: 0.005 seconds\\n';; *) exit 1;; esac\n"
	}
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ %s
binary = %s
*** Targets ***
probe = %s
slaves = different-agent
nomasterpoll = yes
%s
+ site
++ router
host = localhost
++ other
host = example.invalid
`, filepath.Join(dir, "data"), probe, ping, probe, targetOptions)
	flag := "--auto-assign"
	if autoConfig {
		flag = "--auto-config"
		config = strings.Replace(config, "++ router\n", "++ local-only\n", 1)
	}
	for path, data := range map[string][]byte{
		ping:       []byte(script),
		configPath: []byte(config),
		secretPath: []byte("secret\n"),
	} {
		mode := os.FileMode(0600)
		if path == ping {
			mode = 0700
		}
		if err := os.WriteFile(path, data, mode); err != nil {
			t.Fatal(err)
		}
	}
	master, err := smokeping.NewMaster(smokeping.MasterConfig{SlaveName: "agent1", SecretFile: secretPath,
		Targets: map[string]*rrd.SmokeOutput{"site/router": {}}, Pings: map[string]int{"site/router": 1},
		ProbeConfigs: map[string]*smokeping.SenderProbeConfig{"site/router": probeConfig}})
	if err != nil {
		t.Fatal(err)
	}
	received := make(chan string, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/smokeping/assignments" {
			master.ServeHTTP(w, r)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		select {
		case received <- r.FormValue("data"):
		default:
		}
		_, _ = fmt.Fprintln(w, "OK")
	}))
	defer server.Close()
	certPath := filepath.Join(dir, "ca.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(certPath, cert, 0600); err != nil {
		t.Fatal(err)
	}
	start := exec.Command(binary, "--smokeping-config", configPath, "--master-url", server.URL+"/smokeping",
		"--slave-name", "agent1", "--shared-secret", secretPath, flag, "start")
	start.Env = append(os.Environ(), "SSL_CERT_FILE="+certPath)
	if output, err := start.CombinedOutput(); err != nil {
		t.Fatalf("start: %v: %s", err, output)
	}
	defer func() {
		cmd := exec.Command(binary, "--smokeping-config", configPath, "stop")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("stop: %v: %s", err, output)
		}
	}()
	select {
	case data := <-received:
		if !strings.HasPrefix(data, "/site/router\t") {
			t.Fatalf("unexpected submitted result: %q", data)
		}
		if probe == "EchoPingHttp" && !strings.Contains(data, "\tU:0:0.005:") {
			t.Fatalf("locally configured HTTP probe did not return a successful sample: %q", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("auto-assigned sender did not submit probe result")
	}
}

func TestAutoAssignArguments(t *testing.T) {
	for _, args := range [][]string{
		{"--auto-assign", "start"},
		{"--auto-assign", "--smokeping-config", "unused", "--master-url", "https://example.test/smokeping",
			"--slave-name", "agent", "--shared-secret", "secret", "--filter", "/site", "start"},
		{"--auto-config", "start"},
		{"--perl-bootstrap", "start"},
		{"--perl-bootstrap", "--auto-config", "--smokeping-config", "unused", "--master-url", "https://example.test/smokeping",
			"--slave-name", "agent", "--shared-secret", "secret", "start"},
		{"--auto-config", "--auto-assign", "--smokeping-config", "unused", "--master-url", "https://example.test/smokeping",
			"--slave-name", "agent", "--shared-secret", "secret", "start"},
	} {
		if err := run(args); err == nil || !strings.Contains(err.Error(), "--auto-config") {
			t.Fatalf("arguments %q: expected automatic sender option error, got %v", args, err)
		}
	}
}

func TestCoordinatedMaintenanceRejectsDynamicSenderBootstrap(t *testing.T) {
	t.Setenv("ASHTRAY_COORDINATED_SENDER_MAINTENANCE", "1")
	for _, mode := range []string{"--auto-assign", "--auto-config", "--perl-bootstrap"} {
		args := []string{mode, "--smokeping-config", "unused", "--master-url", "https://example.test/smokeping",
			"--slave-name", "agent", "--shared-secret", "secret", "start"}
		if err := run(args); err == nil || !strings.Contains(err.Error(), "static Go sender") {
			t.Fatalf("%s was not rejected before bootstrap: %v", mode, err)
		}
	}
}
