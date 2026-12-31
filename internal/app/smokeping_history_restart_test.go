package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/web"
)

func TestNativeHistoryBeforeFirstSample(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "host.rrd")
	now := time.Now().Unix() / 10 * 10
	args := []string{"create", path, "--start", strconv.FormatInt(now-100, 10), "--step", "10",
		"DS:uptime:GAUGE:20:0:U", "DS:loss:GAUGE:20:0:1", "DS:median:GAUGE:20:0:U",
		"DS:ping1:GAUGE:20:0:U", "RRA:AVERAGE:0.5:1:100"}
	if data, err := exec.Command(command, args...).CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v: %s", err, data)
	}
	for i, stamp := range []int64{now - 50, now - 40, now - 30} {
		update := strconv.FormatInt(stamp, 10) + ":U:0:0.012:0.012"
		if i == 1 {
			update = strconv.FormatInt(stamp, 10) + ":U:1:U:U"
		}
		if data, err := exec.Command(command, "update", path, update).CombinedOutput(); err != nil {
			t.Fatalf("update fixture: %v: %s", err, data)
		}
	}
	rcfg := rrd.SmokeConfig{BaseDir: dir, Command: command, Filename: path, Step: 10, Pings: 1, Archives: []string{"RRA:AVERAGE:0.5:1:100"}}
	output, err := rrd.NewSmoke(context.Background(), rcfg)
	if err != nil {
		t.Fatal(err)
	}
	dashboard, _ := web.NewDashboard(10)
	dashboard.ConfigureLayout(&web.Layout{Rows: []web.LayoutRow{{Columns: []web.LayoutColumn{{Width: 12, Kind: "smoke"}}}}})
	dashboard.ConfigureTargets([]web.Target{{Source: "p", Host: "example.com", Groups: []string{"targets"}}})
	dashboard.ConfigureGroupPlots([]web.GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	dashboard.ConfigureTargetTree([]web.TargetNode{{Label: "target", Source: "p", Group: "targets"}})
	configureHistory(dashboard, Config{
		Probes: []fping.Probe{{Name: "p"}}, ProbeOutputs: map[string][]string{"p": {"rrd"}},
		SmokeRRD:                  map[string]rrd.SmokeConfig{"rrd": rcfg},
		SmokeTargets:              map[string]smokeping.SlaveTarget{"p": {Path: "host", Host: "example.com", Pings: 1}},
		SmokeOverviewMedianColor:  &[3]byte{0x12, 0xab, 0xef},
		SmokeOverviewTimeFormat:   "overview",
		SmokeDetailTimeFormat:     "detail",
		SmokeDetailNoDataColor:    &[3]byte{0xf0, 0xe1, 0xd2},
		SmokeDetailLossBackground: true,
		SmokeDetailLogarithmic:    true,
	}, nil, nil, map[string]*rrd.SmokeOutput{"rrd": output}, nil)

	group := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(group, httptest.NewRequest(http.MethodGet, "/group?source=p&group=targets", nil))
	if group.Code != http.StatusOK || !strings.Contains(group.Body.String(), "No live samples yet") ||
		!strings.Contains(group.Body.String(), "Open RRD history") {
		t.Fatalf("group before first sample: %d %s", group.Code, group.Body)
	}
	q := url.Values{"source": {"p"}, "host": {"example.com"}}
	response := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?"+q.Encode(), nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Historical smoke latency distribution") ||
		!strings.Contains(response.Body.String(), "Graph time: detail (UTC)") ||
		!strings.Contains(response.Body.String(), `data-history-logarithmic="true"`) ||
		!strings.Contains(response.Body.String(), `class="history-nodata" style="fill: #f0e1d2"`) ||
		!strings.Contains(response.Body.String(), `class="history-loss-background" style="fill: #ff8a8a"`) {
		t.Fatalf("history before first sample: %d %s", response.Code, response.Body)
	}
	overview := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(overview, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source=p&group=targets", nil))
	if overview.Code != http.StatusOK || !strings.Contains(overview.Body.String(), "Historical smoke latency distribution") ||
		!strings.Contains(overview.Body.String(), "12.00ms") || !strings.Contains(overview.Body.String(), `class="smoke-median"`) ||
		!strings.Contains(overview.Body.String(), `style="fill: #12abef"`) ||
		!strings.Contains(overview.Body.String(), "Graph time: overview (UTC)") {
		t.Fatalf("overview before first sample: %d %s", overview.Code, overview.Body)
	}
}
