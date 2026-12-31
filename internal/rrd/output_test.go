package rrd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/message"
)

func TestCreateAndUpdate(t *testing.T) {
	dir := t.TempDir()
	logfile := filepath.Join(dir, "calls")
	command := filepath.Join(dir, "rrdtool")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %q\nif [ \"$1\" = create ]; then : > \"$2\"; fi\n", logfile)
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	output, err := New(context.Background(), Config{
		BaseDir: dir, Command: command, Filename: "{source}-{host}-{field}.rrd", Field: "avg",
		Step: 3, DataSources: []string{"DS:latency:GAUGE:4:0:U"}, Archives: []string{"RRA:AVERAGE:0.5:1:1000"},
	})
	if err != nil {
		t.Fatal(err)
	}
	msg := message.Message{Source: "latency", TS: 42, Data: []map[string]any{{"host": "example.com", "avg": 12.34567}}}
	if err := output.Emit(msg); err != nil {
		t.Fatal(err)
	}
	if err := output.Emit(msg); err != nil {
		t.Fatal(err)
	}
	msg.Data[0]["avg"] = true
	if err := output.Emit(msg); err != nil {
		t.Fatal(err)
	}
	msg.Data[0]["avg"] = false
	if err := output.Emit(msg); err != nil {
		t.Fatal(err)
	}
	msg.Data[0]["avg"] = json.Number("7.5")
	if err := output.Emit(msg); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(logfile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(calls), "create ") != 1 || strings.Count(string(calls), "update ") != 5 ||
		!strings.Contains(string(calls), "42:12.3457") || !strings.Contains(string(calls), "42:1.0000") ||
		!strings.Contains(string(calls), "42:0.0000") || !strings.Contains(string(calls), "42:7.5000") {
		t.Fatalf("unexpected rrdtool calls: %s", calls)
	}
}

func TestMissingRRDTool(t *testing.T) {
	_, err := New(context.Background(), Config{
		Command: "missing-ashtray-rrdtool", Filename: "test.rrd", Field: "avg", Step: 3,
		DataSources: []string{"DS:latency:GAUGE:4:0:U"}, Archives: []string{"RRA:AVERAGE:0.5:1:1000"},
	})
	if err == nil {
		t.Fatal("expected missing executable error")
	}
}

func TestParseSeries(t *testing.T) {
	series, err := parseSeries("         latency\n\n100: 1.250000e+01\n110: -nan\n120: 2.500000e+01\n")
	if err != nil || series.From != 90 || series.Until != 120 || series.Step != 10 ||
		len(series.Values) != 3 || series.Values[0] != 12.5 || !math.IsNaN(series.Values[1]) || series.Values[2] != 25 {
		t.Fatalf("unexpected series %#v: %v", series, err)
	}

	for _, invalid := range []string{
		"a b\n100: 1 2\n110: 2 3\n",
		"a\n100: 1\n110: 2\n125: 3\n",
		"a\n100: 1\n110: +Inf\n",
		"a\n100: 1\n110: --nan\n",
		"a\n-9223372036854775808: 1\n0: 2\n",
	} {
		if _, err := parseSeries(invalid); err == nil {
			t.Errorf("accepted invalid RRD data %q", invalid)
		}
	}
}

func TestFetchErrors(t *testing.T) {
	command := filepath.Join(t.TempDir(), "rrdtool")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'fetch failed' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	output, err := New(context.Background(), Config{
		Command: command, Filename: "file.rrd", Field: "avg", Step: 1,
		DataSources: []string{"DS:x:GAUGE:2:0:U"}, Archives: []string{"RRA:AVERAGE:0.5:1:10"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := output.Get(context.Background(), "missing.rrd", 100, 200); err == nil || !strings.Contains(err.Error(), "fetch failed") {
		t.Fatalf("missing fetch diagnostic: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := output.Get(ctx, "missing.rrd", 100, 200); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation: %v", err)
	}
}
