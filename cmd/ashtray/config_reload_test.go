package main

import (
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

func TestSIGHUPReloadKeepsService(t *testing.T) {
	dir := t.TempDir()
	probe := filepath.Join(dir, "fping")
	samples := filepath.Join(dir, "samples")
	script := fmt.Sprintf("#!/bin/sh\nprintf x >> %q\nprintf '127.0.0.1 : 2 4\\n' >&2\n", samples)
	if err := os.WriteFile(probe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	port, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := port.Addr().String()
	port.Close()
	first, second := filepath.Join(dir, "first.yaml"), filepath.Join(dir, "second.yaml")
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	layout := func(n int) string {
		return fmt.Sprintf("layouts:\n  index: {type: index, grid: %dx2, graph: {config: multitarget, fit: 'yes', targets: all}}\n", n)
	}
	write(first, layout(2))
	write(second, layout(4))
	config := func(path, interval string) string {
		return fmt.Sprintf(`probes:
  - {name: ping, type: fping, command: %q, interval: %s, output: [vodka], groups: [{name: hosts, hosts: [127.0.0.1]}]}
plugins:
  - name: vodka
    type: vodka
    apps: {graphsrv: {layout_config_file: %q, graphs: {multitarget: {type: multitarget}}}}
    plugins: [{name: http, type: flask, bind: %q}]
`, probe, interval, path, addr)
	}
	path := filepath.Join(dir, "config.yml")
	write(path, config(first, "1s"))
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
	client := &http.Client{Timeout: time.Second}
	waitLayout := func(n int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			resp, err := client.Get("http://" + addr + "/")
			if err == nil {
				body, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK && strings.Contains(string(body), fmt.Sprintf("--group-columns: %d", n)) {
					return
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("dashboard did not serve layout %d", n)
	}
	waitLayout(2)
	write(path, "probes: [")
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	waitLayout(2)
	write(path, config(second, "25ms"))
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	waitLayout(4)
	deadline := time.Now().Add(3 * time.Second)
	for {
		data, _ := os.ReadFile(samples)
		if len(data) >= 5 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("reloaded interval did not take effect; got %d probe cycles", len(data))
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
