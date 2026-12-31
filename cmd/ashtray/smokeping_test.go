package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSmokePingDaemonLifecycle(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	t.Setenv("ASHTRAY_HOME", "")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	dir := t.TempDir()
	binary := filepath.Join(dir, "ashtray")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, output)
	}
	ping := filepath.Join(dir, "fping")
	if err := os.WriteFile(ping, []byte("#!/bin/sh\nprintf 'localhost : 5\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ local
host = localhost
+ unused
host = unused.example
`, filepath.Join(dir, "data"), ping)
	configPath := filepath.Join(dir, "smokeping.conf")
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	explicitHome := ""
	run := func(action string) (string, error) {
		args := []string{"--smokeping-config", configPath, action}
		if explicitHome != "" {
			args = append(args, "--home", explicitHome)
		}
		if action == "start" || action == "restart" {
			args = append(args, "--filter", "/local$", "--dashboard-listen", address)
		}
		cmd := exec.Command(binary, args...)
		cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(rrdtool)+string(os.PathListSeparator)+os.Getenv("PATH"))
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	if output, err := run("start"); err != nil {
		t.Fatalf("start: %v: %s", err, output)
	}
	t.Cleanup(func() { _, _ = run("stop") })
	pidPath := filepath.Join(dir, "ashtray-go.pid")
	first, err := os.ReadFile(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Get("http://" + address + "/")
	if err != nil {
		t.Fatalf("dashboard: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("dashboard returned %d", response.StatusCode)
	}
	path := filepath.Join(dir, "data", "local.rrd")
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := exec.Command(rrdtool, "lastupdate", path).CombinedOutput()
		if err == nil && strings.Contains(string(data), "U 0 0.005 0.005") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("native target RRD: %s (%v)", data, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(dir, "data", "unused.rrd")); !os.IsNotExist(err) {
		t.Fatalf("filtered target was measured: %v", err)
	}
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second)))
	if output, err := run("restart"); err != nil {
		t.Fatalf("restart: %v: %s", err, output)
	}
	response, err = client.Get("http://" + address + "/")
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("restarted dashboard at overridden address: %v", err)
	}
	response.Body.Close()
	second, err := os.ReadFile(pidPath)
	if err != nil || string(first) == string(second) {
		t.Fatalf("restart did not replace PID: %q %q %v", first, second, err)
	}
	if output, err := run("stop"); err != nil {
		t.Fatalf("stop: %v: %s", err, output)
	}
	if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
		t.Fatalf("pidfile remains after stop: %v", err)
	}
	envHome := t.TempDir()
	t.Setenv("ASHTRAY_HOME", envHome)
	for _, tc := range []struct {
		name, override, wantHome string
	}{
		{"environment", "", envHome},
		{"explicit override", dir, dir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			explicitHome = tc.override
			if output, err := run("start"); err != nil {
				t.Fatalf("start: %v: %s", err, output)
			}
			path := filepath.Join(tc.wantHome, "ashtray-go.pid")
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("PID file not in selected runtime directory: %v", err)
			}
			if output, err := run("stop"); err != nil {
				t.Fatalf("stop: %v: %s", err, output)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("pidfile remains after stop: %v", err)
			}
		})
	}
}

func TestSmokePingServeRejected(t *testing.T) {
	if err := run([]string{"--smokeping-config", "smokeping.conf", "serve"}); err == nil || !strings.Contains(err.Error(), "cannot be used with serve") {
		t.Fatalf("expected serve rejection, got %v", err)
	}
}

func TestSmokePingCheck(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "smokeping.conf")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
@include probes.conf
*** Targets ***
probe = FPing
+ site
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(filepath.Join(dir, "probes.conf"), []byte("*** Probes ***\n+ FPing\nbinary = /not/checked/until/runtime\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"--smokeping-config", path, "--check"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "data")); !os.IsNotExist(err) {
		t.Fatalf("check created the data directory: %v", err)
	}
	if err := run([]string{"--check"}); err == nil {
		t.Fatal("check accepted without native config")
	}
	if err := run([]string{"--smokeping-config", path, "--check", "start"}); err == nil {
		t.Fatal("check accepted with a command")
	}
	if err := os.WriteFile(path, []byte(config+"\nunsupported = value\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"--smokeping-config", path, "--check"}); err == nil {
		t.Fatal("invalid configuration passed check")
	}
}

func TestSmokePingCheckDNSTimeout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "smokeping.conf")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ DNS
binary = /usr/bin/dig
*** Targets ***
probe = DNS
timeout = %%s
+ site
host = localhost
`, filepath.Join(dir, "data"))
	for _, tt := range []struct {
		value string
		valid bool
	}{{"0.1", true}, {"0", false}, {"301", false}, {"bad", false}} {
		if err := os.WriteFile(path, []byte(fmt.Sprintf(config, tt.value)), 0600); err != nil {
			t.Fatal(err)
		}
		err := run([]string{"--smokeping-config", path, "--check"})
		if (err == nil) != tt.valid {
			t.Errorf("timeout %q: %v", tt.value, err)
		}
	}
}

func TestReceiverPeerArguments(t *testing.T) {
	for _, args := range [][]string{
		{"--smokeping-config", "unused", "--receiver-listen", "127.0.0.1:0", "--receiver-peer", "bad", "start"},
		{"--smokeping-config", "unused", "--receiver-listen", "127.0.0.1:0", "--receiver-peer", "=secret", "start"},
		{"--smokeping-config", "unused", "--receiver-listen", "127.0.0.1:0", "--receiver-peer", "name=", "start"},
		{"--smokeping-config", "unused", "--receiver-peer", "name=secret", "start"},
		{"--smokeping-config", "unused", "--master-url", "http://localhost", "--slave-name", "agent", "--shared-secret", "secret", "--receiver-peer", "name=secret", "start"},
		{"--smokeping-config", "unused", "--receiver-listen", "127.0.0.1:0", "--slave-name", "agent", "--receiver-peer", "name=secret", "start"},
	} {
		if err := run(args); err == nil || (!strings.Contains(err.Error(), "distributed mode") && !strings.Contains(err.Error(), "--receiver-peer requires")) {
			t.Fatalf("arguments %q: expected receiver argument error, got %v", args, err)
		}
	}
}
