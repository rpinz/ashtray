package rrd

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSmokeInfoRequestBoundaries(t *testing.T) {
	for _, tc := range []struct {
		filename, start, end string
		pings                int
	}{
		{"relative.rrd", "now-1h", "now", 5},
		{"/tmp/test.rrd", "", "now", 5},
		{"/tmp/test.rrd", "now-1h\n--daemon", "now", 5},
		{"/tmp/test.rrd", "now-1h", "now", 0},
		{"/tmp/test.rrd", "now-1h", "now", 1001},
	} {
		if _, err := GetSmokeInfoStatistics(context.Background(), "/bin/true", tc.filename, tc.start, tc.end, tc.pings); err == nil {
			t.Errorf("accepted invalid request: %+v", tc)
		}
	}
	if _, err := GetSmokeInfoStatistics(context.Background(), "/bin/true", "/tmp/test.rrd", "now-1h", "now", 5); err == nil {
		t.Fatal("accepted malformed graph output")
	}
}

func TestSmokeInfoSpecialPaths(t *testing.T) {
	tool := os.Getenv("REAL_RRDTOOL")
	if tool == "" {
		t.Skip("set REAL_RRDTOOL for archive interoperability")
	}
	for _, name := range []string{"with:colon.rrd", `with\backslash.rrd`, `with\:both.rrd`} {
		t.Run(name, func(t *testing.T) {
			filename := filepath.Join(t.TempDir(), name)
			commands := [][]string{
				{"create", filename, "--start", "1700000100", "--step", "300", "DS:loss:GAUGE:600:0:20", "DS:median:GAUGE:600:0:U",
					"RRA:AVERAGE:0.5:1:100", "RRA:MIN:0.5:1:100", "RRA:MAX:0.5:1:100"},
				{"update", filename, "1700000400:0:0.01", "1700000700:10:0.03", "1700001000:0:0.02"},
			}
			for _, args := range commands {
				out, err := exec.Command(tool, args...).CombinedOutput()
				if err != nil {
					t.Fatalf("rrdtool %s: %v: %s", args[0], err, out)
				}
			}
			stats, err := GetSmokeInfoStatistics(context.Background(), tool, filename, "1700000100", "1700001000", 20)
			if err != nil || math.IsNaN(stats.MedianAverage) || stats.MedianAverage <= 0 || stats.LossMaximum != 0.5 {
				t.Fatalf("unexpected report: %+v, %v", stats, err)
			}
		})
	}
}
