package rrd

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/dynamicaddr"
	"github.com/rpinz/ashtray/internal/message"
)

func TestSmokeValues(t *testing.T) {
	for _, tc := range []struct {
		name   string
		row    map[string]any
		expect []string
	}{
		{"complete", map[string]any{"cnt": 5, "loss": 0.0, "data": []float64{9, 1, 5, 2, 4}}, []string{"U", "0", "0.004", "0.001", "0.002", "0.004", "0.005", "0.009"}},
		{"odd loss", map[string]any{"cnt": json.Number("5"), "loss": 0.2, "data": []any{9, 4, 1, 2}}, []string{"U", "1", "0.004", "0.001", "0.002", "0.004", "0.009", "U"}},
		{"even loss", map[string]any{"cnt": 5, "loss": 0.4, "data": []float64{9, 4, 2}}, []string{"U", "2", "0.004", "U", "0.002", "0.004", "0.009", "U"}},
		{"total loss", map[string]any{"cnt": 5, "loss": 1.0, "data": []float64{}}, []string{"U", "5", "U", "U", "U", "U", "U", "U"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SmokeValues(tc.row, 5)
			if err != nil || !reflect.DeepEqual(got, tc.expect) {
				t.Fatalf("got %v, %v; want %v", got, err, tc.expect)
			}
		})
	}
	for _, row := range []map[string]any{
		{"cnt": 4, "loss": 1.0, "data": []float64{}},
		{"cnt": 5, "loss": 1.0, "data": nil},
		{"cnt": 5, "loss": 0.0, "data": []float64{1}},
		{"cnt": 5, "loss": 0.8, "data": []float64{-1}},
	} {
		if _, err := SmokeValues(row, 5); err == nil {
			t.Errorf("accepted invalid row %#v", row)
		}
	}
}

func TestSmokeEmitWritesDynamicUptime(t *testing.T) {
	dir := t.TempDir()
	addressFile := filepath.Join(dir, "target.adr")
	updated := time.Now().Add(-60 * time.Second).Truncate(time.Second)
	if err := os.WriteFile(addressFile, []byte("192.0.2.1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(addressFile, updated, updated); err != nil {
		t.Fatal(err)
	}
	command := filepath.Join(dir, "rrdtool")
	log := filepath.Join(dir, "updates")
	t.Setenv("FAKE_RRD_UPDATES", log)
	script := `#!/bin/sh
case "$1" in
  create) : > "$2" ;;
  info)
    printf 'rrd_version = "0003"\nstep = 10\n'
    index=0
    for name in uptime loss median ping1 ping2 ping3; do
      maximum=NaN
      if [ "$name" = loss ]; then maximum=3.0; fi
      printf 'ds[%s].index = %s\nds[%s].type = "GAUGE"\nds[%s].minimal_heartbeat = 20\nds[%s].min = 0.0\nds[%s].max = %s\n' \
        "$name" "$index" "$name" "$name" "$name" "$name" "$maximum"
      index=$((index + 1))
    done
    ;;
  update) printf '%s\n' "$3" >> "$FAKE_RRD_UPDATES" ;;
esac
`
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	output, err := NewSmoke(context.Background(), SmokeConfig{
		BaseDir: dir, Command: command, Filename: filepath.Join(dir, "target.rrd"),
		Step: 10, Pings: 3, Archives: []string{"RRA:AVERAGE:0.5:1:100"},
		CreateDirs: true, DynamicAddressFile: addressFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	timestamp := updated.Unix() + 60
	row := map[string]any{"host": "DYNAMIC/hash", "cnt": 3, "loss": 0.0, "data": []float64{1, 2, 3}, dynamicaddr.ModTimeField: updated.Unix()}
	delete(row, dynamicaddr.ModTimeField)
	if err := output.Emit(message.Message{Type: "fping", Source: "dynamic", TS: float64(timestamp), Data: []map[string]any{row}}); err == nil {
		t.Fatal("accepted dynamic result without registration snapshot")
	}
	row[dynamicaddr.ModTimeField] = updated.Unix()
	if err := output.Emit(message.Message{Type: "fping", Source: "dynamic", TS: float64(timestamp), Data: []map[string]any{row}}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(data), fmt.Sprintf("%d:60:0:0.002:0.001:0.002:0.003", timestamp)) {
		t.Fatalf("dynamic uptime update: %s (%v)", data, err)
	}
	row["loss"] = 1.0
	row["data"] = []float64{}
	if err := output.Emit(message.Message{Type: "fping", Source: "dynamic", TS: float64(timestamp + 10), Data: []map[string]any{row}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(addressFile); err != nil {
		t.Fatalf("unreachable dynamic address was removed: %v", err)
	}
	data, err = os.ReadFile(log)
	if err != nil || !strings.Contains(string(data), fmt.Sprintf("%d:U:3:U:U:U:U", timestamp+10)) {
		t.Fatalf("zero-reply update: %s (%v)", data, err)
	}
}

func TestValidateSmokeInfo(t *testing.T) {
	info := `rrd_version = "0003"
step = 10
ds[uptime].index = 0
ds[uptime].type = "GAUGE"
ds[uptime].minimal_heartbeat = 20
ds[uptime].min = 0.0
ds[uptime].max = NaN
ds[loss].index = 1
ds[loss].type = "GAUGE"
ds[loss].minimal_heartbeat = 20
ds[loss].min = 0.0
ds[loss].max = 1.0
ds[median].index = 2
ds[median].type = "GAUGE"
ds[median].minimal_heartbeat = 20
ds[median].min = 0.0
ds[median].max = NaN
ds[ping1].index = 3
ds[ping1].type = "GAUGE"
ds[ping1].minimal_heartbeat = 20
ds[ping1].min = 0.0
ds[ping1].max = NaN
`
	if err := validateSmokeInfo(info, 10, 1); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		strings.Replace(info, "step = 10", "step = 60", 1),
		strings.Replace(info, `ds[loss].type = "GAUGE"`, `ds[loss].type = "COUNTER"`, 1),
		strings.Replace(info, "ds[ping1].index = 3", "ds[ping1].index = 2", 1),
		strings.Replace(info, "ds[loss].max = 1.0", "ds[loss].max = NaN", 1),
		info + "ds[other].index = 4\n",
		info + "step = 10\n",
	} {
		if err := validateSmokeInfo(invalid, 10, 1); err == nil {
			t.Errorf("accepted incompatible RRD metadata: %s", invalid)
		}
	}
}

func TestSmokeFetchSelectsDataSource(t *testing.T) {
	raw := "uptime loss median ping1\n\n100: -nan 2 0.004 0.002\n110: -nan 5 -nan -nan\n"
	series, err := parseSeriesField(raw, "median")
	if err != nil || len(series.Values) != 2 || series.Values[0] != .004 || !math.IsNaN(series.Values[1]) {
		t.Fatalf("unexpected series %#v: %v", series, err)
	}
	for _, invalid := range []struct {
		data, field string
	}{
		{raw, "missing"},
		{strings.Replace(raw, "uptime loss median ping1", "uptime median median ping1", 1), "median"},
		{strings.Replace(raw, "2 0.004 0.002", "2 0.004", 1), "median"},
	} {
		if _, err := parseSeriesField(invalid.data, invalid.field); err == nil {
			t.Errorf("accepted invalid data source %q", invalid.data)
		}
	}
}

func TestSmokeRRDRealInteroperability(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "host.rrd")
	now := time.Now().Unix() / 10 * 10
	args := []string{"create", path, "--start", strconv.FormatInt(now-100, 10), "--step", "10",
		"DS:uptime:GAUGE:20:0:U", "DS:loss:GAUGE:20:0:5", "DS:median:GAUGE:20:0:U",
		"DS:ping1:GAUGE:20:0:U", "DS:ping2:GAUGE:20:0:U", "DS:ping3:GAUGE:20:0:U",
		"DS:ping4:GAUGE:20:0:U", "DS:ping5:GAUGE:20:0:U", "RRA:AVERAGE:0.5:1:100"}
	if data, err := exec.Command(command, args...).CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v: %s", err, data)
	}
	output, err := NewSmoke(context.Background(), SmokeConfig{BaseDir: dir, Command: command, Filename: "{host}.rrd", Step: 10, Pings: 5, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	row := map[string]any{"host": "host", "cnt": 5, "loss": 0.4, "data": []float64{9, 2, 4}}
	if err := output.Emit(message.Message{Type: "fping", Source: "ping", TS: float64(now - 50), Data: []map[string]any{row}}); err != nil {
		t.Fatal(err)
	}
	result, err := exec.Command(command, "lastupdate", path).CombinedOutput()
	if err != nil || !strings.Contains(string(result), "U 2 0.004 U 0.002 0.004 0.009 U") {
		t.Fatalf("unexpected lastupdate: %s (%v)", result, err)
	}
	if err := output.Emit(message.Message{Type: "fping", Source: "ping", TS: float64(now - 40), Data: []map[string]any{row}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		field string
		want  float64
	}{{"median", 4}, {"loss", .4}} {
		series, err := output.Get(context.Background(), path, tc.field, now-60, now-20)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, value := range series.Values {
			found = found || math.Abs(value-tc.want) < 1e-8
		}
		if !found {
			t.Fatalf("%s history missing %v: %#v", tc.field, tc.want, series)
		}
	}
	smoke, err := output.GetSmoke(context.Background(), path, now-60, now-20)
	if err != nil {
		t.Fatal(err)
	}
	foundSmoke := false
	for _, point := range smoke.Points {
		if math.Abs(point.Loss-.4) < 1e-8 && point.Median == 4 && len(point.Pings) == 5 &&
			math.IsNaN(point.Pings[0]) && point.Pings[1] == 2 && point.Pings[2] == 4 &&
			point.Pings[3] == 9 && math.IsNaN(point.Pings[4]) {
			foundSmoke = true
		}
	}
	if !foundSmoke {
		t.Fatalf("ranked RRD history missing expected samples: %#v", smoke)
	}
	row["host"] = "new"
	if err := output.Emit(message.Message{Type: "fping", Source: "ping", TS: float64(now - 40), Data: []map[string]any{row}}); err != nil {
		t.Fatal(err)
	}
	result, err = exec.Command(command, "lastupdate", filepath.Join(dir, "new.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(result), "U 2 0.004 U 0.002 0.004 0.009 U") {
		t.Fatalf("unexpected newly created RRD: %s (%v)", result, err)
	}
	wrong := filepath.Join(dir, "wrong.rrd")
	wrongArgs := append([]string(nil), args...)
	wrongArgs[1] = wrong
	wrongArgs[6] = "DS:uptime:GAUGE:40:0:U"
	if data, err := exec.Command(command, wrongArgs...).CombinedOutput(); err != nil {
		t.Fatalf("create incompatible fixture: %v: %s", err, data)
	}
	row["host"] = "wrong"
	if err := output.Emit(message.Message{Type: "fping", Source: "ping", TS: float64(now - 30), Data: []map[string]any{row}}); err == nil || !strings.Contains(err.Error(), "incompatible RRD") {
		t.Fatalf("incompatible schema accepted: %v", err)
	}
	last, err := exec.Command(command, "last", wrong).CombinedOutput()
	if err != nil || strings.TrimSpace(string(last)) != fmt.Sprint(now-100) {
		t.Fatalf("incompatible file was modified: %s (%v)", last, err)
	}
	goodRow := map[string]any{"host": "host", "cnt": 5, "loss": 0.4, "data": []float64{9, 2, 4}}
	if err := output.Emit(message.Message{Type: "fping", Source: "ping", TS: float64(now - 20), Data: []map[string]any{goodRow, row}}); err == nil {
		t.Fatal("expected invalid schema to reject the batch")
	}
	last, err = exec.Command(command, "last", path).CombinedOutput()
	if err != nil || strings.TrimSpace(string(last)) != fmt.Sprint(now-40) {
		t.Fatalf("valid RRD updated before batch validation: %s (%v)", last, err)
	}
}
