package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestHelperProcess(t *testing.T) {
	if os.Getenv("ASHTRAY_GO_TEST_CHILD") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			if err := run(os.Args[i+1:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(2)
}

func TestVersionDoesNotRequireConfig(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "--home", filepath.Join(t.TempDir(), "missing"), "--version")
	cmd.Env = append(os.Environ(), "ASHTRAY_GO_TEST_CHILD=1")
	output, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(output)) != "ashtray-go "+version {
		t.Fatalf("version output %q: %v", output, err)
	}
}

func TestDefaultHomeDiscovery(t *testing.T) {
	dir := t.TempDir()
	local := filepath.Join(dir, "local")
	user := filepath.Join(dir, "home", ".ashtray")
	app := filepath.Join(dir, "xdg", "ashtray")
	for _, path := range []string{local, user, app} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{user, app} {
		if err := os.WriteFile(filepath.Join(path, "config.yml"), []byte("probes: []\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := findConfigHome([]string{filepath.Join(dir, "missing"), local, user, app})
	if err != nil || got != user {
		t.Fatalf("unexpected discovered home %q: %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(local, "config.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err = findConfigHome([]string{local, user, app})
	if err != nil || got != local {
		t.Fatalf("unexpected local precedence %q: %v", got, err)
	}
}

func TestCLIFindsUserHomeConfig(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, ".ashtray")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	config := `probes:
  - {name: ping, type: fping, output: [vodka], groups: [{name: hosts, hosts: [localhost]}]}
plugins:
  - {name: vodka, type: vodka}
`
	if err := os.WriteFile(filepath.Join(home, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "stop")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "ASHTRAY_GO_TEST_CHILD=1", "HOME="+dir, "ASHTRAY_HOME="+filepath.Join(dir, "missing"), "XDG_CONFIG_HOME="+filepath.Join(dir, "xdg"))
	output, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "stop:") {
		t.Fatalf("CLI did not load home configuration: %s (%v)", output, err)
	}
}

func TestConfiguredFileLogging(t *testing.T) {
	dir := t.TempDir()
	fping := filepath.Join(dir, "fping")
	logPath := filepath.Join(dir, "probe.log")
	if err := os.WriteFile(fping, []byte("#!/bin/sh\nprintf 'example.com: lookup failed\\n' >&2\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`probes:
  - name: latency
    type: fping
    command: %q
    interval: 1s
    output: [metrics]
    groups: [{name: dns, hosts: [example.com]}]
plugins:
  - {name: metrics, type: prometheus, port: 0}
logging:
  version: 1
  formatters:
    simple: {format: "%%(name)s %%(levelname)s: %%(message)s"}
  handlers:
    file: {class: logging.FileHandler, filename: %q, level: DEBUG, formatter: simple}
  loggers:
    ashtray: {level: DEBUG, handlers: [file]}
`, fping, logPath)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "--home", dir, "start", "--no-fork")
	cmd.Env = append(os.Environ(), "ASHTRAY_GO_TEST_CHILD=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(logPath)
		if err == nil && strings.Contains(string(data), "ashtray.plugins.fping WARNING: probe \"latency\": fping: example.com: lookup failed") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("configured log not written: %s (%v)", data, err)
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

func TestQuietForeground(t *testing.T) {
	dir := t.TempDir()
	fping := filepath.Join(dir, "fping")
	if err := os.WriteFile(fping, []byte("#!/bin/sh\nprintf 'example.com : 5\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`probes:
  - name: latency
    type: fping
    output: [vodka]
    groups: [{name: dns, hosts: [example.com]}]
    command: %q
    interval: 1s
plugins:
  - name: vodka
    type: vodka
    apps: {graphsrv: {enabled: true}}
    plugins: [{type: flask, bind: %q}]
`, fping, address)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "--home", dir, "--quiet", "start", "--no-fork")
	cmd.Env = append(os.Environ(), "ASHTRAY_GO_TEST_CHILD=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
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
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get("http://" + address + "/fragments/targets")
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if strings.Contains(string(body), "example.com") {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("quiet dashboard did not start: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("quiet command logged %q", stderr.String())
	}
}

func TestForegroundCommand(t *testing.T) {
	dir := t.TempDir()
	fping := filepath.Join(dir, "fping")
	if err := os.WriteFile(fping, []byte("#!/bin/sh\nprintf 'example.com : 5 10 15\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	layout, err := filepath.Abs("../../examples/custom_layout/layouts.yaml")
	if err != nil {
		t.Fatal(err)
	}

	config := fmt.Sprintf(`probes:
  - name: latency
    type: test_fping
    output: [vodka]
    groups:
      - name: dns
        hosts: [example.com]
plugins:
  - name: test_fping
    type: fping
    command: %q
    interval: 1s
  - name: vodka
    type: vodka
    apps:
      graphsrv:
        layout_config_file: %q
        graphs:
          multitarget: {type: multitarget, id_field: host, plot_y: avg, format_y: ms}
          smokestack: {type: smokestack, id_field: host, plot_y: avg}
    plugins:
      - type: flask
        bind: 127.0.0.1:0
`, fping, layout)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "--home", dir, "start", "--no-fork")
	cmd.Env = append(os.Environ(), "ASHTRAY_GO_TEST_CHILD=1")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	addresses := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			const prefix = "Go preview dashboard listening on "
			if strings.HasPrefix(scanner.Text(), prefix) {
				addresses <- strings.TrimPrefix(scanner.Text(), prefix)
			}
		}
	}()
	var address string
	select {
	case address = <-addresses:
	case <-time.After(5 * time.Second):
		t.Fatal("command did not start listening")
	}
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get("http://" + address + "/fragments/live")
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if strings.Contains(string(body), "example.com") && strings.Contains(string(body), "10.00 ms") {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("dashboard did not display results: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	for path, expected := range map[string]string{
		"/group?source=latency&group=dns":            "smokestack-2",
		"/graph_data?source=latency.dns&targets=all": `"id":"example.com"`,
	} {
		resp, err := client.Get("http://" + address + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), expected) {
			t.Fatalf("%s: %d %q: %v", path, resp.StatusCode, body, err)
		}
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("command shutdown: %v", err)
	}
}
