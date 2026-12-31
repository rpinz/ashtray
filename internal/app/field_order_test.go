package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/logparse"
	"github.com/rpinz/ashtray/internal/message"
)

func TestLogparseFieldOrderFromConfig(t *testing.T) {
	for _, inherited := range []bool{false, true} {
		t.Run(fmt.Sprint("inherited=", inherited), func(t *testing.T) {
			dir := t.TempDir()
			logPath := filepath.Join(dir, "log")
			if err := os.WriteFile(logPath, []byte("value=10\n"), 0600); err != nil {
				t.Fatal(err)
			}
			fields := `fields:
      x: {parser: 'value=(\d+)', type: int}
      z: {eval: '{x} + 1', type: float}
      a: {eval: '{z} + 2', type: float}
`
			probeFields, pluginFields, kind := fields, "", "logparse"
			if inherited {
				probeFields, pluginFields, kind = "", fields, "preset"
			}
			config := fmt.Sprintf(`probes:
  - name: log
    type: %s
    path: %q
    backlog: 100
    output: [vodka]
    %s
plugins:
  - name: preset
    type: logparse
    %s
  - name: vodka
    type: vodka
`, kind, logPath, probeFields, pluginFields)
			if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadConfig(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(cfg.LogProbes[0].FieldOrder, []string{"x", "z", "a"}) {
				t.Fatalf("unexpected field order %v", cfg.LogProbes[0].FieldOrder)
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
			if !errors.Is(err, context.Canceled) || len(result.Data) != 1 || result.Data[0]["a"] != 13.0 {
				t.Fatalf("unexpected result %#v: %v", result, err)
			}
		})
	}
}

func TestLogparseMergedFieldsWarnOnOrderFallback(t *testing.T) {
	dir := t.TempDir()
	config := `probes:
  - name: log
    type: logparse
    path: log.txt
    output: [vodka]
    fields:
      <<: &base
        z: {parser: 'value=(\d+)', type: int}
      a: {eval: '{z} + 1', type: float}
plugins:
  - {name: vodka, type: vodka}
`
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.LogProbes[0].FieldOrder) != 0 || !strings.Contains(strings.Join(cfg.Warnings, "\n"), "field order could not be preserved") {
		t.Fatalf("missing field order warning: %#v", cfg.Warnings)
	}
}
