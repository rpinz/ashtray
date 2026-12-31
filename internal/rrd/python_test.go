package rrd

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func TestPythonRRDInteroperability(t *testing.T) {
	command, python := os.Getenv("REAL_RRDTOOL"), os.Getenv("PYRRD_PYTHON")
	if command == "" || python == "" {
		t.Skip("set REAL_RRDTOOL and PYRRD_PYTHON for Python RRD interoperability")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "python.rrd")
	now := time.Now().Unix()
	create := `import rrdtool, sys
path, now = sys.argv[1], int(sys.argv[2])
rrdtool.create(path, "--start", str(now-20), "--step", "1",
               "DS:latency:GAUGE:10:0:U", "RRA:AVERAGE:0.5:1:60")
rrdtool.update(path, f"{now-5}:12", f"{now-4}:12")
`
	if data, err := exec.CommandContext(context.Background(), python, "-c", create, path, strconv.FormatInt(now, 10)).CombinedOutput(); err != nil {
		t.Fatalf("Python RRD create: %v: %s", err, data)
	}
	output, err := New(context.Background(), Config{
		BaseDir: dir, Command: command, Filename: "python.rrd", Field: "avg", Step: 1,
		DataSources: []string{"DS:latency:GAUGE:10:0:U"}, Archives: []string{"RRA:AVERAGE:0.5:1:60"},
	})
	if err != nil {
		t.Fatal(err)
	}
	series, err := output.Get(context.Background(), "python.rrd", now-6, now-2)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, value := range series.Values {
		found = found || value == 12
	}
	if !found {
		t.Fatalf("Python value missing from Go fetch: %#v", series)
	}
	if err := output.Emit(message.Message{TS: float64(now - 3), Data: []map[string]any{{"avg": 15.0}}}); err != nil {
		t.Fatal(err)
	}
	fetch := `import json, rrdtool, sys
rows = rrdtool.fetch(sys.argv[1], "AVERAGE", "--start", str(int(sys.argv[2])-6), "--end", str(int(sys.argv[2])-1))[2]
print(json.dumps(rows, allow_nan=False))
`
	data, err := exec.CommandContext(context.Background(), python, "-c", fetch, path, strconv.FormatInt(now, 10)).CombinedOutput()
	if err != nil {
		t.Fatalf("Python RRD fetch: %v: %s", err, data)
	}
	var rows [][]*float64
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	found = false
	for _, row := range rows {
		if len(row) == 1 && row[0] != nil && *row[0] == 15 {
			found = true
		}
	}
	if !found {
		t.Fatalf("Go value missing from Python fetch: %s", data)
	}
}
