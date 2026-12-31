package app

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	probeutil "github.com/rpinz/ashtray/internal/probe"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestCoordinatedSenderSchedulerPersistsAckAndFailsClosed(t *testing.T) {
	dir := t.TempDir()
	cfg := maintenancePauseFixture()
	cfg.RuntimeDir = dir
	source := smokeSourceID("site/a")
	target := cfg.SmokeTargets[source]
	target.Pings = 1
	cfg.SmokeTargets[source] = target
	cfg.ProbeOutputs[source] = []string{"smoke_slave"}
	now := time.Now().UTC()
	start, end := now.Add(-time.Minute), now.Add(time.Minute)
	window := smokeping.ReceiverMaintenanceBarrierConfig{Sender: "agent1", Target: target.Path, Host: target.Host,
		Window: "window", Start: start, End: end, Generation: 1}
	receiverDir := filepath.Join(dir, "receiver")
	if err := os.Mkdir(receiverDir, 0700); err != nil {
		t.Fatal(err)
	}
	receiver, err := smokeping.OpenReceiverMaintenanceBarrier(filepath.Join(receiverDir, "state"), window)
	if err != nil {
		t.Fatal(err)
	}
	defer receiver.Close()
	secret := []byte(strings.Repeat("x", 32))
	var resets atomic.Int32
	handler, err := smokeping.NewReceiverMaintenanceControlHandler(receiver, secret, func(smokeping.ReceiverMaintenanceBarrierConfig) error {
		resets.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(handler)
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	secretFile := filepath.Join(dir, "secret")
	if err := os.WriteFile(secretFile, secret, 0600); err != nil {
		t.Fatal(err)
	}
	cfg.SmokeSlave = &smokeping.SlaveConfig{SlaveName: "agent1", MasterURL: server.URL + "/smokeping",
		SecretFile: secretFile, CacheDir: dir, Targets: map[string]smokeping.SlaveTarget{source: target}}
	schedule := fmt.Sprintf(`{"enabled":true,"windows":[{"id":"window","start":%q,"end":%q,"targets":["site/a"],"senders":["agent1"],"action":"pause-measurements"}]}`,
		start.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano))
	path := filepath.Join(dir, "schedule.json")
	if err := os.WriteFile(path, []byte(schedule), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	if _, err := LoadLocalMaintenancePauseFromEnvironment(cfg); err == nil {
		t.Fatal("sender pause enabled without explicit opt-in")
	}
	t.Setenv("ASHTRAY_COORDINATED_SENDER_MAINTENANCE", "1")
	unsupported := cfg
	unsupported.SmokeAlerts = map[string]smokeping.AlertOutputConfig{"other": {}}
	if _, err := loadCoordinatedSenderMaintenance(path, unsupported); err == nil {
		t.Fatal("sender pause accepted an independent alert")
	}
	unsupported = cfg
	unsupported.ProbeOutputs = map[string][]string{source: {"smoke_slave", "vodka"}}
	if _, err := loadCoordinatedSenderMaintenance(path, unsupported); err == nil {
		t.Fatal("sender pause accepted an additional output")
	}
	open := func() *MaintenancePause {
		t.Helper()
		pause, err := loadCoordinatedSenderMaintenance(path, cfg)
		if err != nil {
			t.Fatal(err)
		}
		pause.senderRoots = roots
		slave, err := smokeping.NewSlaveOutput(context.Background(), *cfg.SmokeSlave)
		if err != nil {
			t.Fatal(err)
		}
		if err := pause.bindSenderMaintenance(cfg, slave); err != nil {
			t.Fatal(err)
		}
		return pause
	}
	pause := open()
	pause.now = func() time.Time { return start.Add(-time.Second) }
	if err := pause.cycle(context.Background(), source); err != nil {
		t.Fatal(err)
	}
	pause.now = func() time.Time { return now }
	pause.senderRoots = x509.NewCertPool()
	if err := pause.cycle(context.Background(), source); err == nil || errors.Is(err, probeutil.ErrSkipCycle) || resets.Load() != 0 {
		t.Fatal("unauthenticated receiver caused a pause")
	}
	pause.senderRoots = roots
	if err := pause.cycle(context.Background(), source); !errors.Is(err, probeutil.ErrSkipCycle) || resets.Load() != 1 {
		t.Fatalf("authenticated pause failed: %v", err)
	}
	if err := pause.closeSenderMaintenance(); err != nil {
		t.Fatal(err)
	}
	changed := cfg
	changedSlave := *cfg.SmokeSlave
	changedSlave.MasterURL = "https://different.example/smokeping"
	changed.SmokeSlave = &changedSlave
	changedPause, err := loadCoordinatedSenderMaintenance(path, changed)
	if err != nil {
		t.Fatal(err)
	}
	changedOutput, err := smokeping.NewSlaveOutput(context.Background(), changedSlave)
	if err != nil {
		t.Fatal(err)
	}
	if err := changedPause.bindSenderMaintenance(changed, changedOutput); err == nil {
		_ = changedPause.closeSenderMaintenance()
		t.Fatal("sender checkpoint accepted a changed receiver")
	}
	caFile := filepath.Join(dir, "ca")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_COORDINATED_SENDER_CA_FILE", caFile)
	changedPause, err = loadCoordinatedSenderMaintenance(path, cfg)
	if err != nil {
		t.Fatal(err)
	}
	changedOutput, err = smokeping.NewSlaveOutput(context.Background(), *cfg.SmokeSlave)
	if err != nil {
		t.Fatal(err)
	}
	if err := changedPause.bindSenderMaintenance(cfg, changedOutput); err == nil {
		_ = changedPause.closeSenderMaintenance()
		t.Fatal("sender checkpoint accepted changed trust roots")
	}
	if err := os.Unsetenv("ASHTRAY_COORDINATED_SENDER_CA_FILE"); err != nil {
		t.Fatal(err)
	}
	pause = open()
	defer pause.closeSenderMaintenance()
	var calls, clock atomic.Int32
	pause.now = func() time.Time {
		if clock.Add(1) <= 2 {
			return now
		}
		return end.Add(time.Second)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err = probeutil.RunTimed(pause.WithTimedGate(ctx, source), 10*time.Millisecond,
		func(context.Context) (message.Message, error) { calls.Add(1); return message.Message{}, nil },
		func(message.Message) error { t.Fatal("paused probe emitted"); return nil })
	if err == nil || !strings.Contains(err.Error(), "receiver maintenance readiness") || calls.Load() != 0 || resets.Load() != 1 {
		t.Fatalf("scheduler resumed unsafely: calls=%d resets=%d err=%v", calls.Load(), resets.Load(), err)
	}
	server.Close()
	pause.now = func() time.Time { return now }
	if err := pause.cycle(context.Background(), source); err == nil || errors.Is(err, probeutil.ErrSkipCycle) {
		t.Fatal("lost receiver contact was treated as an acknowledged pause")
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", "")
	if err := os.Unsetenv("ASHTRAY_MAINTENANCE_FILE"); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLocalMaintenancePauseFromEnvironment(cfg); err == nil {
		t.Fatal("removed schedule with existing sender checkpoint")
	}
}
