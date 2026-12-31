package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/rpinz/ashtray/internal/logparse"
	"github.com/rpinz/ashtray/internal/message"
)

func TestProbePluginGroupsMergeWithoutDuplicateOutputs(t *testing.T) {
	dir := t.TempDir()
	config := `probes:
  - name: latency
    type: preset
    output: [vodka]
    groups: [{name: second, hosts: [second-host]}]
plugins:
  - name: preset
    type: fping
    output: [vodka]
    groups: [{name: first, hosts: [first-host]}]
  - {name: vodka, type: vodka}
`
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.Probes[0].Hosts, []string{"first-host", "second-host"}) ||
		!reflect.DeepEqual(cfg.ProbeOutputs["latency"], []string{"vodka"}) {
		t.Fatalf("unexpected merged probe: %#v, %#v", cfg.Probes[0], cfg.ProbeOutputs)
	}
}

func TestNamedProbeGroupsOverrideEarlierGroups(t *testing.T) {
	config := map[string]any{
		"dns": map[string]any{"hosts": []any{"legacy"}},
		"groups": []any{
			map[string]any{"name": "dns", "hosts": []any{"first"}},
			map[string]any{"name": "dns", "hosts": []any{"last"}},
		},
	}
	hosts, err := parseHosts(config)
	if err != nil || !reflect.DeepEqual(hosts, []string{"last"}) {
		t.Fatalf("unexpected hosts %v: %v", hosts, err)
	}
	targets, err := probeTargets("latency", config)
	if err != nil || len(targets) != 1 || targets[0].Host != "last" ||
		!reflect.DeepEqual(targets[0].Groups, []string{"dns"}) {
		t.Fatalf("unexpected targets %#v: %v", targets, err)
	}
}

func TestLogparsePluginFieldsMergeInOrder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "log")
	if err := os.WriteFile(path, []byte("value=4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`probes:
  - name: log
    type: preset
    path: %q
    backlog: 100
    output: [vodka]
    fields:
      z: {type: float}
      a: {eval: '{z} + 2', type: float}
plugins:
  - name: preset
    type: logparse
    fields:
      x: {parser: 'value=(\d+)', type: int}
      z: {eval: '{x} + 1'}
  - {name: vodka, type: vodka}
`, path)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.LogProbes[0].FieldOrder, []string{"x", "z", "a"}) ||
		cfg.LogProbes[0].Fields["z"].Eval != "{x} + 1" || cfg.LogProbes[0].Fields["z"].Type != "float" {
		t.Fatalf("unexpected merged config: %#v", cfg.LogProbes[0])
	}
	probe, err := logparse.New(cfg.LogProbes[0])
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var result message.Message
	err = probe.Run(ctx, func(msg message.Message) error {
		result = msg
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || len(result.Data) != 1 || result.Data[0]["a"] != 7.0 {
		t.Fatalf("unexpected result %#v: %v", result, err)
	}
}
