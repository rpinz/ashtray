package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
)

func TestSmokePingArchivedPresentationWithoutReceiver(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to a real rrdtool executable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	input := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 3
AVERAGE 0.5 1 4000
*** Presentation ***
+ charts
menu = Charts
title = Latest samples
++ median
menu = Median
title = Median
sorter = Median(entries=>3)
+ detail
width = 600
height = 200
loss_background = yes
"Last Hour" 1h
++ loss_colors
0 00ff00 "No loss"
1 ff0000 "Some loss"
*** Probes ***
+ FPing
binary = /not-installed/fping
*** Slaves ***
secrets = %s
+ boomer
display_name = boomer
color = 0000ff
*** Targets ***
probe = FPing
+ site
++ james
host = 127.0.0.1
slaves = boomer
nomasterpoll = yes
title = James
++ both
host = /site/james /site/james~boomer
title = Local and remote James
`, filepath.Join(dir, "data"), filepath.Join(dir, "not-needed-secrets"))
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SmokeMaster != nil || len(cfg.Probes) != 0 || len(cfg.SmokeTargets) != 1 || len(cfg.SmokeComparisons) != 1 {
		t.Fatalf("archive-only presentation constructed a receiver or probes: %+v", cfg)
	}
	var source string
	for name := range cfg.SmokeTargets {
		source = name
	}
	spec := cfg.SmokeRRD["rrd_"+source]
	spec.Command = command
	cfg.SmokeRRD["rrd_"+source] = spec
	timestamp := time.Now().Unix() - 35
	const samples = 18
	snapshots := make(map[string][]byte)
	for _, sender := range []string{"", "boomer"} {
		archive := spec
		values := []string{"U", "0", "0.002", "0.001", "0.002", "0.003"}
		if sender != "" {
			archive.Filename = strings.TrimSuffix(archive.Filename, ".rrd") + "~" + sender + ".rrd"
			values = []string{"U", "1", "0.005", "0.004", "0.005", "U"}
		}
		store, err := rrd.NewSmoke(context.Background(), archive)
		if err != nil {
			t.Fatal(err)
		}
		for i := int64(0); i < samples; i++ {
			if err := store.UpdateRaw(timestamp+i, values); err != nil {
				t.Fatal(err)
			}
		}
		filename := archive.Filename
		if !filepath.IsAbs(filename) {
			filename = filepath.Join(archive.BaseDir, filename)
		}
		snapshots[filename], err = os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done, ready := make(chan error, 1), make(chan struct{})
	go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("archive-only runtime: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("archive-only runtime did not stop")
		}
	}()
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatalf("archive-only startup: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("archive-only startup timed out")
	}
	client := &http.Client{Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	get := func(path string) string {
		t.Helper()
		response, err := client.Get("http://" + listener.Addr().String() + path)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("%s: status=%d err=%v body=%s", path, response.StatusCode, err, body)
		}
		return string(body)
	}
	charts := get("/smoke-charts")
	if !strings.Contains(charts, "persisted RRD sample") || !strings.Contains(charts, "boomer") {
		t.Fatalf("local/remote rankings were not restored: %s", charts)
	}
	overviewQuery := url.Values{"source": {source + "~boomer"}, "group": {"targets"}}
	overview := get("/fragments/smoke-overview?" + overviewQuery.Encode())
	if !strings.Contains(overview, `style="fill: #0000ff"`) {
		t.Fatalf("archived sender overview did not retain sender color: %s", overview)
	}
	comparison := cfg.SmokeComparisons[0]
	query := url.Values{"source": {comparison.Source}, "group": {comparison.Group}, "range": {"1h"}, "until": {fmt.Sprint(timestamp + samples)}}
	group := get("/group?" + query.Encode())
	if !strings.Contains(group, "Open comparison") {
		t.Fatalf("presentation-only target has no comparison link: %s", group)
	}
	overlay := get("/smoke-multihost?" + query.Encode())
	if !strings.Contains(overlay, "Comparison of target median latency") || strings.Count(overlay, "<polyline") < 2 ||
		!strings.Contains(overlay, "boomer") || strings.Contains(overlay, "History unavailable") {
		t.Fatalf("local/remote archive overlay unavailable without receiver: %s", overlay)
	}
	for _, archivedSource := range []string{source, source + "~boomer"} {
		historyQuery := url.Values{"source": {archivedSource}, "host": {"127.0.0.1"}, "range": {"1h"}, "until": {fmt.Sprint(timestamp + samples)}}
		history := get("/smoke-history?" + historyQuery.Encode())
		median := "2.00 ms"
		if archivedSource != source {
			median = "5.00 ms"
		}
		if !strings.Contains(history, "Fetched AVERAGE interval statistics") ||
			!strings.Contains(history, "<td>"+median+"</td>") || !strings.Contains(history, "Median standard deviation") ||
			!strings.Contains(history, "RRDtool graph statistics") {
			t.Fatalf("archive-only statistics missing for %q: %s", archivedSource, history)
		}
		color := "#00ff00"
		if archivedSource != source {
			color = "#ff0000"
		}
		if !strings.Contains(history, `style="fill: `+color+`"`) ||
			!strings.Contains(history, "Median: Some loss") {
			t.Fatalf("native detail loss colors missing for %q: %s", archivedSource, history)
		}
		if count := strings.Count(history, `class="smoke-median"`); count < 2 || count >= samples {
			t.Fatalf("native detail width did not consolidate %q: %d median points", archivedSource, count)
		}
	}
	for filename, before := range snapshots {
		after, err := os.ReadFile(filename)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("archive-only dashboard changed %q: %v", filename, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "data", "site", "both.rrd")); !os.IsNotExist(err) {
		t.Fatalf("presentation-only target created an RRD: %v", err)
	}
}
