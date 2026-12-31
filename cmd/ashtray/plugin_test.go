package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rpinz/ashtray/pluginapi"
)

func TestGoPluginRuntime(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "ashtray")
	plugins := filepath.Join(dir, "plugins")
	if err := os.Mkdir(plugins, 0700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"build", "-o", binary, "."},
		{"build", "-buildmode=plugin", "-o", filepath.Join(plugins, "sample.so"), "../../examples/go_plugin"},
	} {
		cmd := exec.Command("go", args...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v: %s", args, err, output)
		}
	}
	outputPath := filepath.Join(dir, "output.jsonl")
	config := fmt.Sprintf(`ashtray:
  plugin_path: [%q]
probes:
  - name: external_probe
    type: sample_defaults
    host: example.com
    output: [external_output]
plugins:
  - name: sample_defaults
    type: sample
  - name: external_output
    type: sample
    path: %q
`, plugins, outputPath)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "--home", dir, "start", "--no-fork")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, err := os.ReadFile(outputPath)
		if err == nil && len(data) > 0 {
			var msg pluginapi.Message
			if err := json.Unmarshal(data, &msg); err == nil && msg.Source == "external_probe" && msg.Data[0]["host"] == "example.com" {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("plugin output not written: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("plugin shutdown: %v", err)
	}
	badSource := filepath.Join(dir, "bad.go")
	if err := os.WriteFile(badSource, []byte("package main\nvar AshtrayPluginAPIVersion = 999\nfunc main() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	badBuild := exec.Command("go", "build", "-buildmode=plugin", "-o", filepath.Join(plugins, "bad.so"), badSource)
	if output, err := badBuild.CombinedOutput(); err != nil {
		t.Fatalf("build incompatible plugin: %v: %s", err, output)
	}
	badConfig := fmt.Sprintf(`ashtray:
  plugin_path: [%q]
probes:
  - name: bad_probe
    type: bad
    output: [external_output]
plugins:
  - name: external_output
    type: sample
    path: %q
`, plugins, outputPath)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(badConfig), 0600); err != nil {
		t.Fatal(err)
	}
	badRun := exec.Command(binary, "--home", dir, "start", "--no-fork")
	if output, err := badRun.CombinedOutput(); err == nil || !strings.Contains(string(output), "API version") {
		t.Fatalf("incompatible plugin accepted: %v: %s", err, output)
	}
}
