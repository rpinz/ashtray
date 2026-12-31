package app

import (
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
)

func TestNativeDualStackRealLoopbackHistory(t *testing.T) {
	const fping4, fping6, rrdtool = "/bin/fping", "/bin/fping6", "/bin/rrdtool"
	for _, tool := range []string{fping4, fping6, rrdtool} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("real dual-stack loopback test unavailable: %s: %v", tool, err)
		}
	}
	for _, check := range []struct {
		command string
		args    []string
		family  string
	}{
		{fping4, []string{"-4", "-c1", "-t500", "127.0.0.1"}, "IPv4"},
		{fping6, []string{"-6", "-c1", "-t500", "::1"}, "IPv6"},
		{rrdtool, []string{"--version"}, "RRDtool"},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		output, err := exec.CommandContext(ctx, check.command, check.args...).CombinedOutput()
		cancel()
		if err != nil {
			t.Skipf("real dual-stack loopback test unavailable: %s tool/loopback/permissions: %v: %s", check.family, err, output)
		}
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "smokeping.conf")
	config := fmt.Sprintf(`*** General ***
datadir = %s
dualstack_file = pairs.json
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 120
*** Presentation ***
+ detail
width = 600
height = 200
"Recent" 10s
*** Probes ***
+ FPing
binary = %s
protocol = 4
hostinterval = .02
timeout = .5
process_timeout = 2
+ FPing6
binary = %s
pings = 3
hostinterval = .02
timeout = .5
process_timeout = 2
*** Targets ***
probe = FPing
+ Loopback
++ v4
host = 127.0.0.1
++ v6
probe = FPing6
host = ::1
`, filepath.Join(dir, "data"), fping4, fping6)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	pairs := `{"pairs":[{"name":"real-loopback","ipv4":{"target":"Loopback/v4","sender":"local"},"ipv6":{"target":"Loopback/v6","sender":"local"}}]}`
	if err := os.WriteFile(filepath.Join(dir, "pairs.json"), []byte(pairs), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeDualStackComparisons) != 1 {
		t.Fatal("native opt-in did not register the loopback pair")
	}
	comparison := cfg.SmokeDualStackComparisons[0]
	if comparison.IPv4.Source == comparison.IPv6.Source {
		t.Fatal("families share an archive source")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	type archive struct {
		family, filename string
		store            *rrd.SmokeOutput
		pings            int
	}
	var archives []archive
	for _, member := range []struct {
		family, source string
		pings          int
	}{{"IPv4", comparison.IPv4.Source, 1}, {"IPv6", comparison.IPv6.Source, 3}} {
		key := "rrd_" + member.source
		spec := cfg.SmokeRRD[key]
		spec.Command = rrdtool
		cfg.SmokeRRD[key] = spec
		store, err := rrd.NewSmoke(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		archives = append(archives, archive{member.family, spec.Filename, store, member.pings})
	}
	if archives[0].filename == archives[1].filename {
		t.Fatal("families share an RRD file")
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done, ready := make(chan error, 1), make(chan struct{})
	go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("real loopback runtime shutdown: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("real loopback runtime did not stop after cancellation")
		}
	})
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatalf("real loopback runtime startup failed: %v", err)
	case <-ctx.Done():
		t.Fatal("real loopback runtime startup timed out")
	}

	transport := &http.Transport{}
	client := &http.Client{Timeout: 3 * time.Second, Transport: transport}
	t.Cleanup(transport.CloseIdleConnections)
	endpoint := "http://" + listener.Addr().String()
	numericMedian := regexp.MustCompile(`Latest median: [0-9]+(?:\.[0-9]+)? ms`)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	firstKnown := int64(0)
	lastDetail := "waiting for independent real probe updates"
	for {
		select {
		case <-ctx.Done():
			t.Fatalf("real dual-stack measurements/history did not become available: %s", lastDetail)
		case <-ticker.C:
		}
		allMeasured := true
		for _, archive := range archives {
			timestamp, values, exists, err := archive.store.LastRaw(ctx, archive.filename)
			if err != nil {
				t.Fatalf("%s real archive read: %v", archive.family, err)
			}
			if !exists {
				allMeasured = false
				continue
			}
			// Different native probe ping counts establish independent schemas
			// and output, even when both loopbacks have near-identical RTTs.
			if len(values) != archive.pings+3 {
				t.Fatalf("%s archive inherited the other family's schema: %v", archive.family, values)
			}
			median, parseErr := strconv.ParseFloat(values[2], 64)
			if values[1] != "0" || parseErr != nil || math.IsNaN(median) || math.IsInf(median, 0) || median < 0 {
				allMeasured = false
				lastDetail = fmt.Sprintf("%s raw measurements: %v", archive.family, values)
				continue
			}
			if firstKnown == 0 || timestamp < firstKnown {
				firstKnown = timestamp
			}
		}
		// Read completed archive intervals, not the current partly filled
		// second. Timestamps and latency values are never fabricated.
		if !allMeasured || firstKnown == 0 || time.Now().Unix() < firstKnown+5 {
			continue
		}
		end := time.Now().Unix() - 3
		url := fmt.Sprintf("%s/smoke-dualstack?source=%s&group=targets&range=10s&until=%d", endpoint, comparison.Source, end)
		response, err := client.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("real comparison history: HTTP %d: %v: %s", response.StatusCode, err, data)
		}
		body := string(data)
		complete := true
		for _, family := range []struct{ name, host, source string }{
			{"IPv4", "127.0.0.1", comparison.IPv4.Source},
			{"IPv6", "::1", comparison.IPv6.Source},
		} {
			_, panel, found := strings.Cut(body, `data-family="`+family.name+`"`)
			panel, _, _ = strings.Cut(panel, "</section>")
			if !found || !strings.Contains(panel, `data-state="measured"`) ||
				!strings.Contains(panel, "Latest loss: 0.0%") || !numericMedian.MatchString(panel) ||
				!strings.Contains(panel, "destination: "+family.host) ||
				!strings.Contains(panel, "Archive: "+family.source+" / "+family.host) ||
				!strings.Contains(panel, "<circle ") {
				complete = false
				lastDetail = family.name + " panel: " + panel
			}
		}
		if complete {
			t.Log("real IPv4 and IPv6 loopback measurements persisted independently (1/3 ping RRD schemas) and rendered as separate measured history panels")
			return
		}
	}
}
