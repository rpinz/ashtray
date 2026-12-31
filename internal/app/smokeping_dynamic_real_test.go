package app

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/fping"
)

func TestSmokePingDynamicRealRuntime(t *testing.T) {
	ping, rrdtool := os.Getenv("REAL_FPING"), os.Getenv("REAL_RRDTOOL")
	if ping == "" || rrdtool == "" {
		t.Skip("set REAL_FPING and REAL_RRDTOOL to local executables")
	}
	checkCtx, checkCancel := context.WithTimeout(context.Background(), 3*time.Second)
	hostInterval, timeout := 20, 500
	check, checkErr := (fping.Probe{Name: "loopback", Command: ping, Hosts: []string{"127.0.0.1"},
		Count: 3, Period: 20, Interval: time.Second, SmokeMode: true,
		SmokeOptions: fping.SmokeOptions{HostIntervalMillis: &hostInterval, TimeoutMillis: &timeout}}).Once(checkCtx)
	checkCancel()
	if checkErr != nil {
		t.Fatalf("real fping loopback preflight: %v", checkErr)
	}
	if len(check.Data) != 1 || check.Data[0]["loss"] == float64(1) {
		t.Skip("real fping cannot receive loopback ICMP replies in this environment")
	}
	testSmokePingDynamicRuntime(t, ping, rrdtool)
}

func TestSmokePingDynamicRuntimeWithRRD(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	ping := filepath.Join(t.TempDir(), "fping")
	script := "#!/bin/sh\nfor host do :; done\nprintf '%s : 1 2 3\\n' \"$host\" >&2\n"
	if err := os.WriteFile(ping, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	testSmokePingDynamicRuntime(t, ping, rrdtool)
}

func testSmokePingDynamicRuntime(t *testing.T, ping, rrdtool string) {
	t.Helper()
	dir := t.TempDir()
	dataDir, dynamicDir := filepath.Join(dir, "data"), filepath.Join(dir, "dynamic")
	sum := md5.Sum([]byte("local-test-secret"))
	configuredHost := "DYNAMIC/" + base64.RawStdEncoding.EncodeToString(sum[:])
	host := "DYNAMIC"
	config := fmt.Sprintf(`*** General ***
datadir = %s
dyndir = %s
*** Presentation ***
colortext = 123456
colorborder = abcdef
colorbackground = fefcde
graphborders = no
+ detail
width = 300
height = 100
Recent 30s
*** Database ***
step = 1
pings = 3
AVERAGE 0.5 1 300
*** Probes ***
+ FPing
binary = %s
hostinterval = .02
timeout = .5
*** Targets ***
probe = FPing
+ site
++ router
host = %s
menu = Dynamic loopback
`, dataDir, dynamicDir, ping, configuredHost)
	path := filepath.Join(dir, "smokeping.conf")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AllowLegacyDynamicRegistration = true
	for name, output := range cfg.SmokeRRD {
		output.Command = rrdtool
		cfg.SmokeRRD[name] = output
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("runtime shutdown: %v", err)
			}
		case <-time.After(6 * time.Second):
			t.Error("runtime did not shut down")
		}
	}()
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("runtime readiness timed out")
	}
	client := &http.Client{Timeout: 2 * time.Second}
	base := "http://" + listener.Addr().String()
	get := func(path string) (int, string) {
		t.Helper()
		response, err := client.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, string(body)
	}
	query := url.Values{"target": {"site.router"}, "secret": {"local-test-secret"}}
	if code, body := get("/?" + query.Encode()); code != http.StatusOK {
		t.Fatalf("register dynamic loopback: %d %s", code, body)
	}
	addressFile := filepath.Join(dynamicDir, "site", "router.adr")
	address, err := os.ReadFile(addressFile)
	if err != nil || string(address) != "127.0.0.1\n" {
		t.Fatalf("registered address: %q (%v)", address, err)
	}
	registered := time.Now().Add(-60 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(addressFile, registered, registered); err != nil {
		t.Fatal(err)
	}
	rrdFile := filepath.Join(dataDir, "site", "router.rrd")
	deadline := time.Now().Add(10 * time.Second)
	var first int64
	var lastOutput []byte
	for {
		lastOutput, err = exec.CommandContext(ctx, rrdtool, "lastupdate", rrdFile).CombinedOutput()
		lines := strings.Split(strings.TrimSpace(string(lastOutput)), "\n")
		fields := strings.Fields(lines[len(lines)-1])
		if err == nil && len(fields) == 7 {
			ts, tsErr := strconv.ParseInt(strings.TrimSuffix(fields[0], ":"), 10, 64)
			uptime, upErr := strconv.ParseInt(fields[1], 10, 64)
			if tsErr == nil && upErr == nil && uptime == ts-registered.Unix() && fields[2] == "0" {
				for _, value := range fields[3:] {
					if _, err := strconv.ParseFloat(value, 64); err != nil {
						t.Fatalf("missing real fping latency: %s", lastOutput)
					}
				}
				if first == 0 {
					first = ts
				} else if ts >= first+2 {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("real dynamic RRD updates timed out: %s (%v)", lastOutput, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	query = url.Values{"source": {cfg.Probes[0].Name}, "host": {host}, "field": {"median"}}
	if code, body := get("/history?" + query.Encode()); code != http.StatusOK ||
		!strings.Contains(body, "History: "+host+" / median") || !strings.Contains(body, "<polyline") {
		t.Fatalf("dynamic median history: %d %s", code, body)
	}
	query.Del("field")
	if code, body := get("/smoke-history?" + query.Encode()); code != http.StatusOK ||
		!strings.Contains(body, "Historical smoke latency distribution") || !strings.Contains(body, "smoke-median") ||
		!strings.Contains(body, `class="history-uptime-background"`) || !strings.Contains(body, `fill: #ffd3d3`) ||
		!strings.Contains(body, `--smoke-text: #123456`) || !strings.Contains(body, `--smoke-border: #abcdef`) ||
		!strings.Contains(body, `--smoke-background: #fefcde`) || !strings.Contains(body, `no-graph-borders`) ||
		!strings.Contains(body, "Link up: ") || !strings.Contains(body, "(RRDtool graph LAST)") {
		t.Fatalf("dynamic smoke history: %d %s", code, body)
	}
	info, err := os.Stat(addressFile)
	if err != nil || !info.ModTime().Equal(registered) {
		t.Fatalf("poll changed the registration timestamp: %v", err)
	}
	if err := os.Rename(addressFile, addressFile+".saved"); err != nil {
		t.Fatal(err)
	}
	if code, body := get("/smoke-history?" + query.Encode()); code != http.StatusOK ||
		strings.Contains(body, `class="history-uptime-background"`) || strings.Contains(body, "Uptime:") {
		t.Fatalf("history without dynamic address: %d %s", code, body)
	}
}
