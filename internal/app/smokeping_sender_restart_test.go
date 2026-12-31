package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokeSenderRestartSameSecond(t *testing.T) {
	received := make(chan string, 2)
	master := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		received <- r.FormValue("data")
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("OK"))
	}))
	defer master.Close()
	dir := t.TempDir()
	binary, configPath, secret := filepath.Join(dir, "fping"), filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf 'localhost : 1 2 3\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Targets ***
probe = FPing
+ target
host = localhost
`, filepath.Join(dir, "data"), binary)
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, configPath)
	if err != nil {
		t.Fatal(err)
	}
	source := smokeSourceID("target")
	slaveCfg := smokeping.SlaveConfig{MasterURL: master.URL, SlaveName: "agent1", SecretFile: secret, CacheDir: dir, Targets: cfg.SmokeTargets, AllowProtocol2HTTP: true}
	sender, err := smokeping.NewSlaveOutput(context.Background(), slaveCfg)
	if err != nil {
		t.Fatal(err)
	}
	first := time.Now().Unix()
	if err := sender.Emit(message.Message{Type: "fping", Source: source, TS: float64(first), Data: []map[string]any{
		{"host": "localhost", "cnt": 3, "loss": 0.0, "data": []float64{1, 2, 3}},
	}}); err != nil {
		t.Fatal(err)
	}
	<-received
	cfg.SmokeSlave, cfg.SmokeRRD, cfg.DashboardOutput = &slaveCfg, nil, ""
	cfg.ProbeOutputs[source] = []string{"smoke_slave"}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, nil, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	select {
	case data := <-received:
		fields := strings.Split(data, "\t")
		if len(fields) != 3 {
			t.Fatalf("unexpected sender data %q", data)
		}
		ts, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || ts <= first {
			t.Fatalf("sender reused timestamp %d after %d: %v", ts, first, err)
		}
	case err := <-done:
		done <- err
		t.Fatalf("sender stopped after restart: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("sender did not submit after restart")
	}
}
