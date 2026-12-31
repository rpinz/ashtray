package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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

func TestSmokeOverviewWidthUsesRealRRD(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL for the overview width integration test")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "host.rrd")
	now := time.Now().Unix() / 10 * 10
	create := []string{"create", path, "--start", strconv.FormatInt(now-1120, 10), "--step", "10",
		"DS:uptime:GAUGE:20:0:U", "DS:loss:GAUGE:20:0:3", "DS:median:GAUGE:20:0:U",
		"DS:ping1:GAUGE:20:0:U", "DS:ping2:GAUGE:20:0:U", "DS:ping3:GAUGE:20:0:U",
		"RRA:AVERAGE:0.5:1:300", "RRA:AVERAGE:0.5:5:300"}
	if data, err := exec.Command(command, create...).CombinedOutput(); err != nil {
		t.Fatalf("create RRD: %v: %s", err, data)
	}
	updates := []string{"update", path}
	for i := 0; i < 110; i++ {
		value := 0.0
		if i%5 == 0 {
			value = 0.01
		}
		updates = append(updates, fmt.Sprintf("%d:U:0:%g:%g:%g:%g", now-1110+int64(i)*10, value, value, value, value))
	}
	if data, err := exec.Command(command, updates...).CombinedOutput(); err != nil {
		t.Fatalf("update RRD: %v: %s", err, data)
	}
	rcfg := rrd.SmokeConfig{BaseDir: dir, Command: command, Filename: path, Step: 10, Pings: 3,
		Archives: []string{"RRA:AVERAGE:0.5:1:300", "RRA:AVERAGE:0.5:5:300"}}
	output, err := rrd.NewSmoke(context.Background(), rcfg)
	if err != nil {
		t.Fatal(err)
	}
	dashboard, _ := web.NewDashboard(10)
	dashboard.ConfigureTargets([]web.Target{{Source: "p", Host: "h", Groups: []string{"targets"}}})
	dashboard.ConfigureGroupPlots([]web.GroupPlot{{Source: "p", Name: "targets", Field: "median"}})
	configureHistory(dashboard, Config{
		Probes: []fping.Probe{{Name: "p"}}, ProbeOutputs: map[string][]string{"p": {"rrd"}},
		SmokeRRD:           map[string]rrd.SmokeConfig{"rrd": rcfg},
		SmokeTargets:       map[string]smokeping.SlaveTarget{"p": {Path: "host", Host: "h", Pings: 3}},
		SmokeOverviewRange: "1000s", SmokeOverviewWidth: 20, SmokeOverviewHeight: 80,
	}, nil, nil, map[string]*rrd.SmokeOutput{"rrd": output}, nil)
	response := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source=p&group=targets", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.Contains(body, "RRD history") ||
		!strings.Contains(body, "2.00ms") || strings.Contains(body, "10.00ms") {
		t.Fatalf("overview did not use graph-width consolidation: %d %s", response.Code, body)
	}
}
