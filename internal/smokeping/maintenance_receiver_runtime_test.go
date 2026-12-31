package smokeping

import (
	"context"
	"crypto/tls"
	"crypto/x509"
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

	"github.com/rpinz/ashtray/internal/rrd"
)

func TestCoordinatedReceiverJournalAndReplay(t *testing.T) {
	command, err := exec.LookPath("rrdtool")
	if err != nil {
		t.Skip("rrdtool unavailable")
	}

	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Second).Add(2 * time.Second)
	cfg := ReceiverMaintenanceBarrierConfig{Sender: "agent1", Target: "site/a", Window: "window",
		Start: start, End: start.Add(3 * time.Second), Generation: 1}
	secret := []byte(strings.Repeat("x", 32))
	secretFile := filepath.Join(dir, "secret")
	if err := os.WriteFile(secretFile, secret, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: command,
		Filename: filepath.Join(dir, "data.rrd"), Step: 1, Pings: 1, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	masterCfg := MasterConfig{SlaveName: "agent1", Secret: secret, JournalFile: filepath.Join(dir, "journal"),
		Targets: map[string]*rrd.SmokeOutput{cfg.Target: store}, Pings: map[string]int{cfg.Target: 1}}
	open := func() (*Master, *httptest.Server, *x509.CertPool) {
		t.Helper()
		master, err := NewMasterGroup([]MasterConfig{masterCfg})
		if err != nil {
			t.Fatal(err)
		}
		if err := master.EnableMaintenance(filepath.Join(dir, "barrier"), cfg); err != nil {
			t.Fatal(err)
		}
		server := httptest.NewTLSServer(master)
		roots := x509.NewCertPool()
		roots.AddCert(server.Certificate())
		return master, server, roots
	}
	master, server, roots := open()
	defer func() { server.Close(); _ = master.CloseMaintenance() }()
	slave, err := NewSlaveOutput(context.Background(), SlaveConfig{MasterURL: server.URL + "/smokeping",
		SlaveName: cfg.Sender, SecretFile: secretFile, CacheDir: dir,
		Targets: map[string]SlaveTarget{"source": {Path: cfg.Target, Host: "host", Pings: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	slave.client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	before := slaveRecord{Path: cfg.Target, Host: "host", Time: time.Now().Unix() - 2, Values: []string{"U", "0", "0.01", "0.01"}}
	if err := slave.submit(before); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Until(cfg.Start) + 10*time.Millisecond)
	endpoint := server.URL + "/smokeping/maintenance"
	for _, action := range []string{"begin", "ack"} {
		if err := SendMaintenanceControl(context.Background(), roots, endpoint, cfg, secret, action); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	if err := slave.submit(before); err == nil {
		t.Fatal("accepted old sample during pause")
	}
	server.Close()
	if err := master.CloseMaintenance(); err != nil {
		t.Fatal(err)
	}
	master, server, roots = open()
	slave.config.MasterURL = server.URL + "/smokeping"
	slave.client.CloseIdleConnections()
	slave.client.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	endpoint = server.URL + "/smokeping/maintenance"
	time.Sleep(time.Until(cfg.End.Add(time.Second)) + 10*time.Millisecond)
	if err := SendMaintenanceControl(context.Background(), roots, endpoint, cfg, secret, "ready"); err != nil {
		t.Fatal(err)
	}
	if err := slave.submit(before); err == nil {
		t.Fatal("accepted old generation after receiver restart and expiry")
	}
	after := slaveRecord{Path: cfg.Target, Time: time.Now().Unix(), Generation: 1, Values: before.Values}
	if err := slave.submit(after); err != nil {
		t.Fatal(err)
	}
	raw, err := exec.Command(command, "lastupdate", filepath.Join(dir, "data.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(raw), fmt.Sprint(after.Time)+":") {
		t.Fatalf("post-window observation missing: %s (%v)", raw, err)
	}
	fetched, err := exec.Command(command, "fetch", filepath.Join(dir, "data.rrd"), "AVERAGE",
		"--start", strconv.FormatInt(cfg.Start.Unix()-1, 10), "--end", strconv.FormatInt(cfg.End.Unix(), 10),
		"--resolution", "1").CombinedOutput()
	if err != nil {
		t.Fatalf("fetch maintenance gap: %s (%v)", fetched, err)
	}
	unknownRows := 0
	for _, line := range strings.Split(string(fetched), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		ts, parseErr := strconv.ParseInt(strings.TrimSuffix(fields[0], ":"), 10, 64)
		if parseErr != nil || ts <= cfg.Start.Unix() || ts > cfg.End.Unix() {
			continue
		}
		unknownRows++
		for _, value := range fields[1:] {
			if !strings.Contains(strings.ToLower(value), "nan") {
				t.Fatalf("RRD interpolated across maintenance at %d: %s", ts, line)
			}
		}
	}
	if unknownRows == 0 {
		t.Fatalf("fetch omitted maintenance gap: %s", fetched)
	}
	slave.spool.Master = slave.config.MasterURL
	slave.spool.Records = []slaveRecord{before}
	if err := slave.save(); err != nil {
		t.Fatal(err)
	}
	if err := slave.flush(); err != nil || len(slave.spool.Records) != 1 {
		t.Fatalf("replayed old sender record was lost: %v", err)
	}
	if err := slave.EnableMaintenanceGeneration(1); err == nil {
		t.Fatal("enabled new generation with an old record still queued")
	}
	reopened, err := NewSlaveOutput(context.Background(), slave.config)
	if err != nil || len(reopened.spool.Records) != 1 || reopened.spool.Records[0].Generation != 0 {
		t.Fatalf("old generation did not survive sender restart: %+v, %v", reopened, err)
	}
}

func TestCoordinatedSampleRejectsUnauthenticatedAcknowledgement(t *testing.T) {
	dir := t.TempDir()
	secretFile := filepath.Join(dir, "secret")
	if err := os.WriteFile(secretFile, []byte(strings.Repeat("x", 32)), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("OK\n"))
	}))
	defer server.Close()
	slave, err := NewSlaveOutput(context.Background(), SlaveConfig{MasterURL: server.URL + "/smokeping",
		SlaveName: "agent1", SecretFile: secretFile, CacheDir: dir,
		Targets: map[string]SlaveTarget{"source": {Path: "site/a", Host: "host", Pings: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	slave.client = server.Client()
	if err := slave.SetMaintenanceRoots(nil); err != nil {
		t.Fatal(err)
	}
	for _, generation := range []uint64{0, 1} {
		slave.spool.Records = []slaveRecord{{Path: "site/a", Host: "host", Time: time.Now().Unix(),
			Generation: generation, Values: []string{"U", "0", "0.01", "0.01"}}}
		if err := slave.save(); err != nil {
			t.Fatal(err)
		}
		if err := slave.flush(); err != nil || len(slave.spool.Records) != 1 {
			t.Fatalf("forged generation %d acknowledgement discarded a sample: %v", generation, err)
		}
		reopened, err := NewSlaveOutput(context.Background(), slave.config)
		if err != nil || len(reopened.spool.Records) != 1 || reopened.spool.Records[0].Generation != generation {
			t.Fatalf("generation %d was not durable after forged acknowledgement: %+v, %v", generation, reopened, err)
		}
	}
}
