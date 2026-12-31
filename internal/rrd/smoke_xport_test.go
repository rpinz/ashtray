package rrd

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSmokeWidthExportPathsAndBounds(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, `host\:one\test.rrd`)
	create := []string{"create", path, "--start", "1700000000", "--step", "10",
		"DS:uptime:GAUGE:20:0:U", "DS:loss:GAUGE:20:0:1", "DS:median:GAUGE:20:0:U",
		"DS:ping1:GAUGE:20:0:U", "RRA:AVERAGE:0.5:1:100"}
	for _, args := range [][]string{create, {"update", path, "1700000010:100:0:0.001:0.001", "1700000020:200:1:U:U", "1700000030:U:0:0.003:0.003"}} {
		if output, err := exec.Command(command, args...).CombinedOutput(); err != nil {
			t.Fatalf("rrdtool: %v: %s", err, output)
		}
	}
	store, err := NewSmoke(context.Background(), SmokeConfig{BaseDir: dir, Command: command, Filename: path,
		Step: 10, Pings: 1, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := store.GetSmokeForWidth(context.Background(), path, 1700000000, 1700000030, 20)
	if err != nil || len(result.Points) != 3 || result.Points[0].Uptime != 100 || result.Points[1].Uptime != 200 ||
		!math.IsNaN(result.Points[2].Uptime) || result.Points[0].Median != 1 ||
		!math.IsNaN(result.Points[1].Median) || result.Points[2].Median != 3 {
		t.Fatalf("width export: %+v %v", result, err)
	}
	detail, err := store.GetSmokeDetailForWidth(context.Background(), path, 1700000000, 1700000030, 20)
	if err != nil || detail.GraphStats != nil || detail.DetailStats == nil || detail.DetailStats.UptimeLast != 200 || detail.Step != result.Step || len(detail.Points) != 3 ||
		detail.Points[0].Median != 1 || !math.IsNaN(detail.Points[1].Median) || detail.Points[2].Median != 3 {
		t.Fatalf("detail width export: %+v %v", detail, err)
	}
	plot, err := store.GetSmokePlotForWidth(context.Background(), path, 1700000000, 1700000030, 20)
	if err != nil || plot.GraphStats != nil || plot.DetailStats != nil || plot.Step != detail.Step ||
		len(plot.Points) != 3 || plot.Points[2].Median != 3 {
		t.Fatalf("plot width export: %+v %v", plot, err)
	}
	for _, width := range []int{0, 9, 4097} {
		if _, err := store.GetSmokeForWidth(context.Background(), path, 1700000000, 1700000030, width); err == nil ||
			!strings.Contains(err.Error(), "width") {
			t.Errorf("accepted width %d: %v", width, err)
		}
		if _, err := store.GetSmokeDetailForWidth(context.Background(), path, 1700000000, 1700000030, width); err == nil ||
			!strings.Contains(err.Error(), "width") {
			t.Errorf("accepted detail width %d: %v", width, err)
		}
		if _, err := store.GetSmokePlotForWidth(context.Background(), path, 1700000000, 1700000030, width); err == nil ||
			!strings.Contains(err.Error(), "width") {
			t.Errorf("accepted plot width %d: %v", width, err)
		}
	}
	unknown, err := store.GetSmokeForWidth(context.Background(), path, 1699999900, 1699999930, 20)
	if err != nil || unknown.GraphStats == nil || !math.IsNaN(unknown.GraphStats.MedianAverage) ||
		unknown.GraphStats.ReplyDeviationAverage != 0 {
		t.Fatalf("unknown graph statistics: %+v %v", unknown.GraphStats, err)
	}
	unknown, err = store.GetSmokeDetailForWidth(context.Background(), path, 1699999900, 1699999930, 20)
	if err != nil || unknown.DetailStats == nil || !math.IsNaN(unknown.DetailStats.MedianAverage) ||
		!math.IsNaN(unknown.DetailStats.LossAverage) {
		t.Fatalf("unknown detail statistics: %+v %v", unknown.DetailStats, err)
	}
}
