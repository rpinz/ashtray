package whisper

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	gowhisper "github.com/go-graphite/go-whisper"

	"github.com/rpinz/ashtray/internal/message"
)

func TestWriteAndRead(t *testing.T) {
	dir := t.TempDir()
	output, err := New(Config{BaseDir: dir, Filename: "{source}-{host}-{field}.wsp", Field: "avg", Retention: []string{"1s:1d"}, AggregationMethod: "average", XFilesFactor: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Unix() - 10
	msg := message.Message{Source: "latency", TS: float64(ts), Data: []map[string]any{{"host": "example.com", "avg": json.Number("12.5")}}}
	if err := output.Emit(msg); err != nil {
		t.Fatal(err)
	}
	db, err := gowhisper.Open(filepath.Join(dir, "latency-example.com-avg.wsp"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	series, err := db.Fetch(int(ts-1), int(ts+2))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, value := range series.Values() {
		if value == 12.5 {
			found = true
		}
	}
	if !found {
		t.Fatalf("written value not found in %v", series.Values())
	}
}

func TestPythonInteroperability(t *testing.T) {
	python := os.Getenv("PYWHISPER_PYTHON")
	if python == "" {
		t.Skip("set PYWHISPER_PYTHON to a Python with whisper for interoperability tests")
	}
	dir := t.TempDir()
	ts := time.Now().Unix() - 10
	output, err := New(Config{BaseDir: dir, Filename: "{host}.wsp", Field: "avg", Retention: []string{"1s:1d"}, AggregationMethod: "average", XFilesFactor: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	if err := output.Emit(message.Message{TS: float64(ts), Data: []map[string]any{{"host": "go", "avg": 12.5}}}); err != nil {
		t.Fatal(err)
	}
	pythonPath := filepath.Join(dir, "python.wsp")
	create := `import sys, whisper
whisper.create(sys.argv[1], [(1, 86400)], aggregationMethod='average', xFilesFactor=0.5)
whisper.update(sys.argv[1], 3.0, int(sys.argv[2]))
`
	if data, err := exec.CommandContext(context.Background(), python, "-c", create, pythonPath, strconv.FormatInt(ts, 10)).CombinedOutput(); err != nil {
		t.Fatalf("Python create: %v: %s", err, data)
	}
	if err := output.Emit(message.Message{TS: float64(ts + 1), Data: []map[string]any{{"host": "python", "avg": 9.5}}}); err != nil {
		t.Fatal(err)
	}
	read := `import json, sys, whisper
start = int(sys.argv[2])
print(json.dumps(whisper.fetch(sys.argv[1], start-1, start+3)[1]))
`
	for _, tc := range []struct {
		name string
		want float64
	}{{"go", 12.5}, {"python", 9.5}} {
		data, err := exec.CommandContext(context.Background(), python, "-c", read, filepath.Join(dir, tc.name+".wsp"), strconv.FormatInt(ts, 10)).CombinedOutput()
		if err != nil {
			t.Fatalf("Python fetch %s: %v: %s", tc.name, err, data)
		}
		var values []*float64
		if err := json.Unmarshal(data, &values); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, value := range values {
			if value != nil && *value == tc.want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: value %v missing from %s", tc.name, tc.want, data)
		}
	}
}

func TestBooleanValues(t *testing.T) {
	dir := t.TempDir()
	output, err := New(Config{BaseDir: dir, Filename: "flags.wsp", Field: "flag", Retention: []string{"1s:1d"}, AggregationMethod: "average", XFilesFactor: 0.5})
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Unix() - 10
	for i, value := range []bool{true, false} {
		if err := output.Emit(message.Message{TS: float64(ts + int64(i)), Data: []map[string]any{{"flag": value}}}); err != nil {
			t.Fatal(err)
		}
	}
	series, err := output.Get("flags.wsp", ts-1, ts+3)
	if err != nil {
		t.Fatal(err)
	}
	foundTrue, foundFalse := false, false
	for _, value := range series.Values {
		foundTrue = foundTrue || value == 1
		foundFalse = foundFalse || value == 0
	}
	if !foundTrue || !foundFalse {
		t.Fatalf("missing boolean values: %v", series.Values)
	}
}

func TestInvalidConfig(t *testing.T) {
	_, err := New(Config{Filename: "file", Field: "avg", Retention: []string{"1s:1d"}, AggregationMethod: "unknown", XFilesFactor: 0.5})
	if err == nil {
		t.Fatal("expected invalid aggregation method error")
	}
}
