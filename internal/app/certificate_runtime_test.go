package app

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReceiverCertificateWatchRunsForAssignedTarget(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("certificate watch sent an HTTP request")
	}))
	defer server.Close()
	host, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	events := filepath.Join(dir, "events")
	notify := filepath.Join(dir, "notify")
	if err := os.WriteFile(notify, []byte("#!/bin/sh\nprintf '%s %s %s\\n' \"$1\" \"$3\" \"$6\" >> '"+events+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	path, secret := filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /missing/fping
*** Alerts ***
to = |%s
from = alerts@example.invalid
+ cert
type = rtt
pattern = >1
comment = certificate notifications
*** Targets ***
probe = FPing
slaves = agent1
nomasterpoll = yes
alerts = cert
certificate_watch = yes
certificate_port = %s
+ service
host = %s
`, filepath.Join(dir, "data"), notify, port, host)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	for name, store := range cfg.SmokeRRD {
		store.Command = rrdtool
		cfg.SmokeRRD[name] = store
	}
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reserved.Addr().String()
	reserved.Close()
	cfg.SmokeMaster = &SmokeMasterConfig{Listen: address, Senders: []SmokeMasterSender{{Name: "agent1", SecretFile: secret}}, AllowProtocol2HTTP: true}
	dashboard, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done, ready := make(chan error, 1), make(chan struct{})
	go func() { done <- RunReady(ctx, dashboard, cfg, func() { close(ready) }) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatalf("startup: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("startup timeout")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		data, err := os.ReadFile(events)
		if err == nil {
			if !strings.Contains(string(data), "certificate status: error 1\n") {
				t.Fatalf("unexpected certificate notification: %q", data)
			}
			break
		}
		if !os.IsNotExist(err) || time.Now().After(deadline) {
			t.Fatalf("certificate notification not delivered: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
