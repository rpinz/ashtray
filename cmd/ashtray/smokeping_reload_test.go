package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/app"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokeReloadRejectsStatefulModes(t *testing.T) {
	for _, name := range []string{"ASHTRAY_MAINTENANCE_FILE", "ASHTRAY_INCIDENT_TRACE_CONFIG", "ASHTRAY_INCIDENT_TRACE_VANTAGE", "ASHTRAY_TIMING_DIAGNOSTICS_CONFIG"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	base := app.Config{DashboardOutput: "vodka"}
	if err := smokeReloadScope(base); err != nil {
		t.Fatal(err)
	}
	for name, modify := range map[string]func(*app.Config){
		"receiver": func(c *app.Config) { c.SmokeMaster = &app.SmokeMasterConfig{} },
		"sender":   func(c *app.Config) { c.SmokeSlave = &smokeping.SlaveConfig{} },
		"alerts":   func(c *app.Config) { c.SmokeAlerts = map[string]smokeping.AlertOutputConfig{"a": {}} },
		"rawlog":   func(c *app.Config) { c.SmokeRawLogs = map[string]smokeping.RawLogConfig{"a": {}} },
		"dynamic":  func(c *app.Config) { c.SmokeDynamicTargets = map[string]string{"a": "x"} },
		"metrics":  func(c *app.Config) { c.Prometheus = map[string]int{"p": 9090} },
	} {
		cfg := base
		modify(&cfg)
		if err := smokeReloadScope(cfg); err == nil {
			t.Errorf("%s unexpectedly supported", name)
		}
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", "schedule")
	if err := smokeReloadScope(base); err == nil {
		t.Fatal("maintenance unexpectedly supported")
	}
}

func TestSmokePingReloadPreservesRRD(t *testing.T) {
	tool, err := exec.LookPath("rrdtool")
	if err != nil {
		t.Skip("rrdtool is not installed")
	}
	dir := t.TempDir()
	probe := filepath.Join(dir, "fping")
	if err := os.WriteFile(probe, []byte("#!/bin/sh\nprintf 'localhost : 5\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := reserved.Addr().String()
	reserved.Close()
	configPath := filepath.Join(dir, "smokeping.conf")
	config := func(extra string) string {
		t.Helper()
		targets := "*** Targets ***\nprobe = FPing\n+ first\nhost = localhost\n" + extra
		if err := os.WriteFile(filepath.Join(dir, "targets.conf"), []byte(targets), 0600); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
@include targets.conf
`, filepath.Join(dir, "data"), probe)
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(configPath, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(config(""))
	logPath := filepath.Join(dir, "log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "--home", dir, "--smokeping-config", configPath, "--dashboard-listen", addr, "start", "--no-fork")
	cmd.Env = append(os.Environ(), "ASHTRAY_GO_TEST_CHILD=1", "PATH="+filepath.Dir(tool))
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	last := func(name string) int64 {
		data, err := exec.Command(tool, "last", filepath.Join(dir, "data", name+".rrd")).Output()
		if err != nil {
			return 0
		}
		value, _ := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
		return value
	}
	wait := func(description string, condition func() bool) {
		t.Helper()
		deadline := time.Now().Add(12 * time.Second)
		for time.Now().Before(deadline) {
			if condition() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		log, _ := os.ReadFile(logPath)
		t.Fatalf("waiting for %s; log: %s", description, log)
	}
	wait("first RRD", func() bool { return last("first") > 0 })
	before := last("first")
	firstRRD := filepath.Join(dir, "data", "first.rrd")
	secondRRD := filepath.Join(dir, "data", "second.rrd")
	if err := os.Link(firstRRD, secondRRD); err != nil {
		t.Fatal(err)
	}
	write(config("+ second\nhost = localhost\n"))
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	wait("aliased RRD rejection", func() bool {
		log, _ := os.ReadFile(logPath)
		return strings.Contains(string(log), "aliases existing target")
	})
	if err := os.Remove(secondRRD); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	wait("replacement RRD updates", func() bool {
		return last("second") > 0 && last("first") > before
	})
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestSmokePingReloadAndRollback(t *testing.T) {
	dir := t.TempDir()
	rrdtool := filepath.Join(dir, "rrdtool")
	if err := os.WriteFile(rrdtool, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	gate, probeStarted := filepath.Join(dir, "gate"), filepath.Join(dir, "probe-started")
	probe := filepath.Join(dir, "fping")
	script := fmt.Sprintf("#!/bin/sh\nprintf x > %q\nwhile [ ! -e %q ]; do /bin/sleep 0.02; done\nexit 1\n", probeStarted, gate)
	if err := os.WriteFile(probe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := reserved.Addr().String()
	reserved.Close()
	configPath := filepath.Join(dir, "smokeping.conf")
	config := func(extra string) string {
		return fmt.Sprintf(`*** General ***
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
+ old
host = localhost
nomasterpoll = yes
%s`, filepath.Join(dir, "data"), probe, extra)
	}
	good := "+ good\nhost = localhost\nnomasterpoll = yes\n"
	broken := "+ broken\nhost = localhost\n"
	write := func(contents string) {
		t.Helper()
		if err := os.WriteFile(configPath, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(config(""))
	logPath := filepath.Join(dir, "log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "--home", dir, "--smokeping-config", configPath, "--dashboard-listen", addr, "start", "--no-fork")
	cmd.Env = append(os.Environ(), "ASHTRAY_GO_TEST_CHILD=1", "PATH="+dir)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	client := &http.Client{Timeout: time.Second}
	wait := func(description string, condition func() bool) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if condition() {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		log, _ := os.ReadFile(logPath)
		t.Fatalf("waiting for %s; log: %s", description, log)
	}
	body := func() string {
		resp, err := client.Get("http://" + addr + "/")
		if err != nil {
			return ""
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		return string(data)
	}
	wait("initial dashboard", func() bool { return strings.Contains(body(), "old") })
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	wait("unchanged configuration", func() bool {
		log, _ := os.ReadFile(logPath)
		return strings.Contains(string(log), "SmokePing configuration unchanged")
	})
	write("invalid configuration")
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	wait("rejected invalid config", func() bool {
		log, _ := os.ReadFile(logPath)
		return strings.Contains(string(log), "reload rejected")
	})
	if !strings.Contains(body(), "old") {
		t.Fatal("invalid reload discarded the running dashboard")
	}
	write(config(good))
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	wait("new target", func() bool { return strings.Contains(body(), "good") })
	write(strings.Replace(config(good), "step = 1", "step = 2", 1))
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	wait("rejected RRD schema change", func() bool {
		log, _ := os.ReadFile(logPath)
		return strings.Contains(string(log), "changing existing RRD configuration")
	})
	if !strings.Contains(body(), "good") {
		t.Fatal("incompatible RRD candidate interrupted the dashboard")
	}
	write(config(good + broken))
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	wait("candidate activation", func() bool {
		log, _ := os.ReadFile(logPath)
		return strings.Count(string(log), "SmokePing configuration reloaded") >= 2
	})
	write("invalid configuration after activation")
	wait("candidate probe", func() bool {
		_, err := os.Stat(probeStarted)
		return err == nil
	})
	if err := os.Remove(rrdtool); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	wait("rollback retry", func() bool {
		log, _ := os.ReadFile(logPath)
		return strings.Contains(string(log), "rollback failed; retrying")
	})
	if err := os.WriteFile(rrdtool, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	wait("rollback", func() bool {
		log, _ := os.ReadFile(logPath)
		return strings.Contains(string(log), "previous SmokePing configuration restored")
	})
	wait("restored snapshot", func() bool {
		page := body()
		return strings.Contains(page, "good") && !strings.Contains(page, "broken")
	})
	if err := os.Remove(gate); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(probeStarted); err != nil {
		t.Fatal(err)
	}
	write(config(good + broken))
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	wait("second candidate", func() bool {
		log, _ := os.ReadFile(logPath)
		return strings.Count(string(log), "SmokePing configuration reloaded") >= 3
	})
	wait("second candidate probe", func() bool {
		_, err := os.Stat(probeStarted)
		return err == nil
	})
	if err := os.Remove(rrdtool); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	wait("second rollback retry", func() bool {
		log, _ := os.ReadFile(logPath)
		return strings.Count(string(log), "rollback failed; retrying") >= 2
	})
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
