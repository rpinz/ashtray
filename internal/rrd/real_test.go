package rrd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func TestRealRRDTool(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable for interoperability testing")
	}

	dir := t.TempDir()
	output, err := New(context.Background(), Config{
		BaseDir: dir, Command: command, Filename: "test.rrd", Field: "avg", Step: 1,
		DataSources: []string{"DS:latency:GAUGE:10:0:U"}, Archives: []string{"RRA:AVERAGE:0.5:1:60"},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	for _, timestamp := range []int64{now - 3, now - 2} {
		if err := output.Emit(message.Message{TS: float64(timestamp), Data: []map[string]any{{"avg": 12.0}}}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := exec.Command(command, "fetch", filepath.Join(dir, "test.rrd"), "AVERAGE", "--start", strconv.FormatInt(now-4, 10), "--end", strconv.FormatInt(now-1, 10)).CombinedOutput()
	if err != nil {
		t.Fatalf("rrdtool fetch: %v: %s", err, data)
	}
	found := false
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			if value, err := strconv.ParseFloat(fields[1], 64); err == nil && value == 12 {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("RRD fetch did not contain written value: %s", data)
	}
	series, err := output.Get(context.Background(), "test.rrd", now-4, now-1)
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, value := range series.Values {
		found = found || value == 12
	}
	if !found || series.Step != 1 {
		t.Fatalf("unexpected RRD series: %#v", series)
	}
}
