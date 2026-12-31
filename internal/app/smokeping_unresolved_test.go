package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSmokePingUnresolvedTargetAlertsAndRRD(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	ping := filepath.Join(dir, "fping")
	notifier := filepath.Join(dir, "notify")
	events := filepath.Join(dir, "events")
	if err := os.WriteFile(ping, []byte("#!/bin/sh\nprintf 'invalid.invalid: Name or service not known\\n' >&2\nexit 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notifier, []byte("#!/bin/sh\nprintf '%s|%s|%s\\n' \"$1\" \"$3\" \"$6\" > \"$EVENTS\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EVENTS", events)
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Alerts ***
to = |%s
from = alerts@example.net
edgetrigger = yes
+ loss
type = loss
pattern = ==100%%
comment = target down
*** Targets ***
probe = FPing
alerts = loss
+ site
host = invalid.invalid
`, filepath.Join(dir, "data"), ping, notifier)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	marker := instrumentSmokeRRD(t, &cfg, rrdtool, dir)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, listener, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		event, alertErr := os.ReadFile(events)
		if _, err := os.Stat(marker); err == nil && alertErr == nil && string(event) == "loss|loss: 100%|1\n" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("RRD update or alert timed out: %q (%v)", event, alertErr)
		}
		time.Sleep(10 * time.Millisecond)
	}
	result, err := exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "data", "site.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(result), "U 3 U U U U") {
		t.Fatalf("RRD %q (%v)", result, err)
	}
}
