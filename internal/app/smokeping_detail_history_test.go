package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/web"
)

func TestNativeConfiguredDetailHistory(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 300
pings = 1
AVERAGE 0.5 1 288
AVERAGE 0.5 144 3000
*** Presentation ***
+ overview
width = 720
height = 80
range = 30m
+ detail
width = 600
height = 200
"Last 3 Hours" 3h
"Last 400 Days" 400d
"Just now" 1s
*** Probes ***
+ FPing
binary = /usr/bin/fping
*** Targets ***
probe = FPing
+ site
host = localhost
`, dir)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	rrdPath := filepath.Join(dir, "site.rrd")
	args := []string{"create", rrdPath, "--start", strconv.FormatInt(now-3600, 10), "--step", "300",
		"DS:uptime:GAUGE:600:0:U", "DS:loss:GAUGE:600:0:1", "DS:median:GAUGE:600:0:U",
		"DS:ping1:GAUGE:600:0:U", "RRA:AVERAGE:0.5:1:288", "RRA:AVERAGE:0.5:144:3000"}
	if data, err := exec.Command(command, args...).CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v: %s", err, data)
	}
	stamp := (now - 1800) / 300 * 300
	updates := []string{"update", rrdPath, fmt.Sprintf("%d:U:0:0.01:0.01", stamp),
		fmt.Sprintf("%d:U:0:0.02:0.02", stamp+300)}
	if data, err := exec.Command(command, updates...).CombinedOutput(); err != nil {
		t.Fatalf("update fixture: %v: %s", err, data)
	}
	stores := make(map[string]*rrd.SmokeOutput)
	for name, spec := range cfg.SmokeRRD {
		spec.Command = command
		cfg.SmokeRRD[name] = spec
		stores[name], err = rrd.NewSmoke(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
	}
	dashboard, _ := web.NewDashboard(10)
	dashboard.ConfigureTargets(cfg.Targets)
	dashboard.ConfigureGroupPlots(cfg.GroupPlots)
	configureHistory(dashboard, cfg, nil, nil, stores, nil)
	query := url.Values{"source": {cfg.Probes[0].Name}, "host": {"localhost"}}
	timestamps := regexp.MustCompile(`(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ) to (\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ)`)
	overview := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(overview, httptest.NewRequest(http.MethodGet, "/fragments/smoke-overview?source="+url.QueryEscape(cfg.Probes[0].Name)+"&group=targets", nil))
	matches := timestamps.FindStringSubmatch(overview.Body.String())
	if overview.Code != http.StatusOK || len(matches) != 3 ||
		!strings.Contains(overview.Body.String(), "grid-template-columns: max-content minmax(0, 720px)") ||
		!strings.Contains(overview.Body.String(), "height: 80px") {
		t.Fatalf("configured overview: %d %s", overview.Code, overview.Body)
	}
	start, err1 := time.Parse(time.RFC3339, matches[1])
	end, err2 := time.Parse(time.RFC3339, matches[2])
	if err1 != nil || err2 != nil || end.Sub(start) < 30*time.Minute || end.Sub(start) > 40*time.Minute {
		t.Fatalf("overview range: %v to %v (%v, %v)", start, end, err1, err2)
	}
	for _, span := range []string{"", "400d", "1s"} {
		if span != "" {
			query.Set("range", span)
		}
		response := httptest.NewRecorder()
		dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?"+query.Encode(), nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Last 400 Days") ||
			!strings.Contains(response.Body.String(), "grid-template-columns: max-content minmax(0, 600px)") ||
			!strings.Contains(response.Body.String(), "height: 200px") {
			t.Fatalf("range %q: %d %s", span, response.Code, response.Body)
		}
		if span == "" && !strings.Contains(response.Body.String(), `class="smoke-median"`) {
			t.Fatalf("configured default range omitted measured history: %s", response.Body)
		}
		matches := timestamps.FindStringSubmatch(response.Body.String())
		if len(matches) != 3 {
			t.Fatalf("range %q: missing timestamps", span)
		}
		from, err1 := time.Parse(time.RFC3339, matches[1])
		until, err2 := time.Parse(time.RFC3339, matches[2])
		expected, tolerance := 3*time.Hour, 10*time.Minute
		if span == "400d" {
			expected, tolerance = 400*24*time.Hour, 24*time.Hour
		} else if span == "1s" {
			expected, tolerance = time.Second, 20*time.Minute
		}
		if err1 != nil || err2 != nil || until.Sub(from) < expected-tolerance || until.Sub(from) > expected+tolerance {
			t.Fatalf("range %q: got %v to %v (%v, %v), expected approximately %v", span, from, until, err1, err2, expected)
		}
	}
	query.Set("range", "3h")
	query.Set("until", strconv.FormatInt(now-2700, 10))
	older := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(older, httptest.NewRequest(http.MethodGet, "/smoke-history?"+query.Encode(), nil))
	if older.Code != http.StatusOK || strings.Contains(older.Body.String(), `class="smoke-median"`) ||
		!strings.Contains(older.Body.String(), "No latency samples in this interval.") {
		t.Fatalf("older window should exclude newer data: %d %s", older.Code, older.Body)
	}
	query.Set("until", strconv.FormatInt(now, 10))
	query.Set("zoom", "1800")
	zoomed := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(zoomed, httptest.NewRequest(http.MethodGet, "/smoke-history?"+query.Encode(), nil))
	if zoomed.Code != http.StatusOK || !strings.Contains(zoomed.Body.String(), "Zoom window: 1800 seconds") ||
		!strings.Contains(zoomed.Body.String(), `class="smoke-median"`) {
		t.Fatalf("zoomed RRD history: %d %s", zoomed.Code, zoomed.Body)
	}
	query.Del("zoom")
	query.Del("until")
	query.Set("range", "400d")
	query.Set("embedded", "1")
	query.Set("index", "1")
	response := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-history?"+query.Encode(), nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "<h3>Last 400 Days</h3>") ||
		!strings.Contains(response.Body.String(), "Historical smoke latency distribution") {
		t.Fatalf("comparison chart: %d %s", response.Code, response.Body)
	}
}
