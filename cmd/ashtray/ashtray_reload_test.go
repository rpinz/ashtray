package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/app"
	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/web"
)

func TestAshtrayReplacementScope(t *testing.T) {
	for _, name := range []string{"ASHTRAY_MAINTENANCE_FILE", "ASHTRAY_INCIDENT_TRACE_CONFIG", "ASHTRAY_INCIDENT_TRACE_VANTAGE", "ASHTRAY_TIMING_DIAGNOSTICS_CONFIG"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	cfg := app.Config{DashboardOutput: "vodka", Probes: []fping.Probe{{Name: "ping"}}, ProbeOutputs: map[string][]string{"ping": {"vodka"}}}
	if err := ashtrayReloadScope(cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Layout = web.DefaultLayout()
	if err := ashtrayReloadScope(cfg); err == nil {
		t.Fatal("custom layout unexpectedly eligible for replacement")
	}
	cfg.Layout = nil
	cfg.Prometheus = map[string]int{"metrics": 9090}
	if err := ashtrayReloadScope(cfg); err == nil {
		t.Fatal("extra output unexpectedly eligible for replacement")
	}
}

func TestAshtrayReplacementPreservesCLIOverrides(t *testing.T) {
	dir := t.TempDir()
	write := func(path string, contents []byte, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, contents, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	certPath, keyPath := filepath.Join(dir, "cert"), filepath.Join(dir, "key")
	authPath, probePath := filepath.Join(dir, "auth"), filepath.Join(dir, "fping")
	configPath, logPath := filepath.Join(dir, "config.yml"), filepath.Join(dir, "log")
	write(certPath, certPEM, 0600)
	write(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0600)
	write(authPath, []byte("operator:password\n"), 0600)
	write(probePath, []byte("#!/bin/sh\nprintf '127.0.0.1 : 2 4\\n127.0.0.2 : 2 4\\n' >&2\n"), 0700)
	config := func(bind, hosts string) []byte {
		return []byte(fmt.Sprintf(`probes:
  - {name: ping, type: fping, command: %q, interval: 100ms, output: [vodka], groups: [{name: hosts, hosts: %s}]}
plugins:
  - name: vodka
    type: vodka
    plugins: [{name: http, type: flask, bind: %q}]
`, probePath, hosts, bind))
	}
	oldHosts := "[{host: 127.0.0.1, name: OldTarget}]"
	newHosts := "[{host: 127.0.0.1, name: OldTarget}, {host: 127.0.0.2, name: NewTarget}]"
	write(configPath, config("127.0.0.1:61000", oldHosts), 0600)
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := reserved.Addr().String()
	reserved.Close()
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "--home", dir,
		"--dashboard-listen", addr, "--dashboard-auth-file", authPath,
		"--dashboard-tls-cert", certPath, "--dashboard-tls-key", keyPath, "start", "--no-fork")
	cmd.Env = append(os.Environ(), "ASHTRAY_GO_TEST_CHILD=1")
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
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}, Timeout: time.Second}
	defer client.CloseIdleConnections()
	page := func(auth bool) (int, string) {
		request, _ := http.NewRequest(http.MethodGet, "https://"+addr+"/", nil)
		if auth {
			request.SetBasicAuth("operator", "password")
		}
		resp, err := client.Do(request)
		if err != nil {
			return 0, ""
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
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
	signal := func() {
		t.Helper()
		if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
	}
	wait("initial TLS dashboard", func() bool {
		status, body := page(true)
		return status == http.StatusOK && strings.Contains(body, "OldTarget")
	})
	write(configPath, config("127.0.0.1:61001", newHosts), 0600)
	write(authPath, []byte("invalid\n"), 0600)
	signal()
	wait("rejected invalid auth override", func() bool {
		log, _ := os.ReadFile(logPath)
		return strings.Contains(string(log), "dashboard auth file must contain")
	})
	if status, body := page(true); status != http.StatusOK || strings.Contains(body, "NewTarget") {
		t.Fatal("invalid credentials changed the running service")
	}
	write(authPath, []byte("operator:password\n"), 0600)
	if err := os.Remove(certPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(keyPath); err != nil {
		t.Fatal(err)
	}
	client.CloseIdleConnections()
	signal()
	wait("replacement with retained CLI overrides", func() bool {
		status, body := page(true)
		return status == http.StatusOK && strings.Contains(body, "NewTarget")
	})
	if status, _ := page(false); status != http.StatusUnauthorized {
		t.Fatalf("unauthenticated dashboard returned %d", status)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestAshtrayReplacementAndRollback(t *testing.T) {
	dir := t.TempDir()
	probe := filepath.Join(dir, "fping")
	samples := filepath.Join(dir, "samples")
	script := fmt.Sprintf("#!/bin/sh\nprintf x >> %q\nprintf '127.0.0.1 : 2 4\\n127.0.0.2 : 2 4\\n' >&2\n", samples)
	write := func(path, contents string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(probe, script, 0700)
	gate, probeStarted := filepath.Join(dir, "gate"), filepath.Join(dir, "probe-started")
	broken := filepath.Join(dir, "broken")
	write(broken, fmt.Sprintf("#!/bin/sh\nprintf x > %q\nwhile [ ! -e %q ]; do /bin/sleep 0.02; done\nexit 1\n", probeStarted, gate), 0700)
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := reserved.Addr().String()
	reserved.Close()
	configPath := filepath.Join(dir, "config.yml")
	config := func(interval string, extraHost, extraProbe bool, brokenCommand string) string {
		hosts := "[{host: 127.0.0.1, name: OldTarget}]"
		if extraHost {
			hosts = "[{host: 127.0.0.1, name: OldTarget}, {host: 127.0.0.2, name: NewTarget}]"
		}
		extra := ""
		if extraProbe {
			extra = fmt.Sprintf("  - {name: broken, type: fping, command: %q, interval: 30ms, output: [vodka], groups: [{name: hosts, hosts: [127.0.0.3]}]}\n", brokenCommand)
		}
		return fmt.Sprintf(`probes:
  - {name: ping, type: fping, command: %q, interval: %s, output: [vodka], groups: [{name: hosts, hosts: %s}]}
%splugins:
  - name: vodka
    type: vodka
    plugins: [{name: http, type: flask, bind: %q}]
`, probe, interval, hosts, extra, addr)
	}
	write(configPath, config("400ms", false, false, ""), 0600)
	logPath := filepath.Join(dir, "log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "--home", dir, "start", "--no-fork")
	cmd.Env = append(os.Environ(), "ASHTRAY_GO_TEST_CHILD=1")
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
	hasLog := func(text string) bool {
		log, _ := os.ReadFile(logPath)
		return strings.Contains(string(log), text)
	}
	signal := func() {
		t.Helper()
		if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
	}
	wait("initial dashboard", func() bool { return strings.Contains(body(), "OldTarget") })
	write(configPath, config("30ms", false, false, ""), 0600)
	signal()
	wait("in-place interval reload", func() bool { return hasLog("configuration reloaded") })
	write(configPath, config("30ms", true, true, filepath.Join(dir, "missing")), 0600)
	signal()
	wait("rejected preflight", func() bool { return hasLog("configuration reload rejected") })
	if strings.Contains(body(), "NewTarget") {
		t.Fatal("invalid candidate changed the dashboard")
	}
	unsafe := strings.Replace(config("30ms", true, false, ""), "output: [vodka]", "output: [vodka, metrics]", 1) +
		"  - {name: metrics, type: prometheus, port: 0}\n"
	write(configPath, unsafe, 0600)
	signal()
	wait("rejected extra output", func() bool { return hasLog("replacement requires dashboard-only") })
	if strings.Contains(body(), "NewTarget") {
		t.Fatal("unsafe candidate changed the dashboard")
	}
	unsupportedLogging := config("30ms", true, false, "") + "logging:\n  version: 1\n  handlers:\n    file: {class: logging.handlers.RotatingFileHandler}\n"
	write(configPath, unsupportedLogging, 0600)
	signal()
	wait("rejected logging change", func() bool {
		return hasLog("dashboard security, logging or plugin paths requires restart")
	})
	if strings.Contains(body(), "NewTarget") {
		t.Fatal("candidate with unsupported logging changed the dashboard")
	}
	oldLog, _ := os.ReadFile(logPath)
	rejections := strings.Count(string(oldLog), "changing listener, runtime directory")
	write(configPath, strings.Replace(config("30ms", true, false, ""), addr, "127.0.0.1:61000", 1), 0600)
	signal()
	wait("rejected listener change without override", func() bool {
		log, _ := os.ReadFile(logPath)
		return strings.Count(string(log), "changing listener, runtime directory") > rejections
	})
	if strings.Contains(body(), "NewTarget") {
		t.Fatal("listener change without override changed the dashboard")
	}
	write(configPath, config("400ms", true, false, ""), 0600)
	signal()
	wait("replacement target", func() bool { return strings.Contains(body(), "NewTarget") })
	wait("replacement acknowledgement", func() bool { return hasLog("Ashtray configuration replaced") })
	write(configPath, config("50ms", true, false, ""), 0600)
	signal()
	wait("in-place update after replacement", func() bool {
		log, _ := os.ReadFile(logPath)
		return strings.Count(string(log), "configuration reloaded") >= 2
	})
	write(configPath, config("50ms", true, true, broken), 0600)
	signal()
	wait("candidate activation", func() bool {
		log, _ := os.ReadFile(logPath)
		return strings.Count(string(log), "Ashtray configuration replaced") >= 2
	})
	write(configPath, "probes: [", 0600)
	wait("candidate probe", func() bool {
		_, err := os.Stat(probeStarted)
		return err == nil
	})
	if err := os.Remove(probe); err != nil {
		t.Fatal(err)
	}
	write(gate, "", 0600)
	wait("rollback retry", func() bool { return hasLog("Ashtray rollback failed; retrying") })
	write(probe, script, 0700)
	wait("rollback", func() bool { return hasLog("previous Ashtray configuration restored") })
	wait("restored snapshot", func() bool {
		page := body()
		return strings.Contains(page, "NewTarget") && !strings.Contains(page, "broken")
	})
	before, _ := os.ReadFile(samples)
	deadline := time.Now().Add(800 * time.Millisecond)
	for {
		after, _ := os.ReadFile(samples)
		if len(after) >= len(before)+3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("rollback did not restore the in-place interval")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
