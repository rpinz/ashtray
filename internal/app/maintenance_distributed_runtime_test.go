package app

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"fmt"
	"net"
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
)

func TestCoordinatedSenderReceiverRuntimePauseRestartAndOutage(t *testing.T) {
	command, err := exec.LookPath("rrdtool")
	if err != nil {
		t.Skip("rrdtool unavailable")
	}
	dir := t.TempDir()
	senderDir, receiverDir := filepath.Join(dir, "sender"), filepath.Join(dir, "receiver")
	for _, path := range []string{senderDir, receiverDir} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	secretFile, caFile := filepath.Join(dir, "secret"), filepath.Join(dir, "ca")
	if err := os.WriteFile(secretFile, []byte(strings.Repeat("x", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	certServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	cert, ca := certServer.TLS.Certificates[0], certServer.Certificate().Raw
	certServer.Close()
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca}), 0600); err != nil {
		t.Fatal(err)
	}
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reservation.Addr().String()
	_ = reservation.Close()
	source := smokeSourceID("site/a")
	target := smokeping.SlaveTarget{Path: "site/a", Host: "192.0.2.1", Pings: 1}
	receiver := maintenanceTestConfig()
	receiver.RuntimeDir, receiver.Limit = receiverDir, 100
	receiver.SmokeTargets = map[string]smokeping.SlaveTarget{source: target}
	receiver.SmokeTargetSlaves = map[string][]string{source: {"agent1"}}
	receiver.SmokeRRD = map[string]rrd.SmokeConfig{"rrd_" + source: {
		Command: command, Filename: filepath.Join(receiverDir, "a.rrd"), Step: 1, Pings: 1,
		Archives: []string{"RRA:AVERAGE:0.5:1:100"},
	}}
	receiver.SmokeMaster = &SmokeMasterConfig{Listen: address, Senders: []SmokeMasterSender{{Name: "agent1", SecretFile: secretFile}},
		TLS: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}}
	marker, binary := filepath.Join(senderDir, "probes"), filepath.Join(senderDir, "fping")
	script := fmt.Sprintf("#!/bin/sh\nprintf x >> %q\nprintf '192.0.2.1 : 1\\n' >&2\n", marker)
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	sender := maintenancePauseFixture()
	sender.RuntimeDir, sender.Limit = senderDir, 100
	sender.SmokeTargets = map[string]smokeping.SlaveTarget{source: target}
	sender.ProbeOutputs = map[string][]string{source: {"smoke_slave"}}
	sender.Probes = []fping.Probe{{Name: source, Command: binary, Hosts: []string{target.Host},
		Count: 1, Period: 1, Interval: time.Second, SmokeMode: true}}
	sender.SmokeSlave = &smokeping.SlaveConfig{MasterURL: "https://" + address + "/smokeping", SlaveName: "agent1",
		SecretFile: secretFile, CacheDir: senderDir, Targets: sender.SmokeTargets}
	start := time.Now().UTC().Truncate(time.Second).Add(3 * time.Second)
	end := start.Add(8 * time.Second)
	schedule := fmt.Sprintf(`{"enabled":true,"windows":[{"id":"window","start":%q,"end":%q,"targets":["site/a"],"senders":["agent1"],"action":"pause-measurements"}]}`,
		start.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano))
	path := filepath.Join(dir, "schedule")
	if err := os.WriteFile(path, []byte(schedule), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	t.Setenv("ASHTRAY_COORDINATED_RECEIVER_MAINTENANCE", "1")
	t.Setenv("ASHTRAY_COORDINATED_SENDER_MAINTENANCE", "1")
	t.Setenv("ASHTRAY_COORDINATED_SENDER_CA_FILE", caFile)
	startRuntime := func(cfg Config) (context.CancelFunc, <-chan error) {
		t.Helper()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done, ready := make(chan error, 1), make(chan struct{})
		go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
		select {
		case <-ready:
		case err := <-done:
			cancel()
			t.Fatalf("runtime startup: %v", err)
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("runtime startup timed out")
		}
		return cancel, done
	}
	stop := func(cancel context.CancelFunc, done <-chan error) {
		t.Helper()
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("runtime stop: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("runtime stop timed out")
		}
	}
	receiverCancel, receiverDone := startRuntime(receiver)
	defer func() {
		if receiverCancel != nil {
			stop(receiverCancel, receiverDone)
		}
	}()
	senderCancel, senderDone := startRuntime(sender)
	defer func() {
		if senderCancel != nil {
			stop(senderCancel, senderDone)
		}
	}()
	time.Sleep(time.Until(start.Add(2 * time.Second)))
	before, err := os.ReadFile(marker)
	if err != nil || len(before) == 0 {
		t.Fatalf("sender did not probe before maintenance: %q, %v", before, err)
	}
	stop(receiverCancel, receiverDone)
	receiverCancel = nil
	select {
	case err := <-senderDone:
		if err == nil || !strings.Contains(err.Error(), "receiver maintenance") {
			t.Fatalf("sender did not fail closed on receiver outage: %v", err)
		}
		senderCancel = nil
	case <-time.After(3 * time.Second):
		t.Fatal("sender did not stop on receiver outage")
	}
	during, err := os.ReadFile(marker)
	if err != nil || len(during) != len(before) {
		t.Fatalf("sender probed during maintenance: %q, %v", during, err)
	}
	receiverCancel, receiverDone = startRuntime(receiver)
	senderCancel, senderDone = startRuntime(sender)
	time.Sleep(time.Until(end.Add(2 * time.Second)))
	deadline := time.Now().Add(4 * time.Second)
	for {
		raw, err := exec.Command(command, "lastupdate", filepath.Join(receiverDir, "a~agent1.rrd")).Output()
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		if err == nil && len(lines) > 1 {
			fields := strings.Fields(lines[len(lines)-1])
			if len(fields) > 0 {
				ts, _ := strconv.ParseInt(strings.TrimSuffix(fields[0], ":"), 10, 64)
				if ts > end.Unix() {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			select {
			case err := <-senderDone:
				senderCancel = nil
				t.Fatalf("sender stopped before resuming: %v", err)
			default:
			}
			t.Fatalf("receiver did not persist a new generation: %s (%v)", raw, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	after, err := os.ReadFile(marker)
	if err != nil || len(after) <= len(during) {
		t.Fatalf("sender did not resume after maintenance: %q, %v", after, err)
	}
}
