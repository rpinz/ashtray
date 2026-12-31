package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/web"
)

func TestSmokePingRemoteAlerts(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	command, events := filepath.Join(dir, "notify"), filepath.Join(dir, "events")
	script := []byte("#!/bin/sh\nprintf '%s|%s|%s|%s|%s\\n' \"$1\" \"$2\" \"$3\" \"$4\" \"$6\" >> \"$ALERT_EVENTS\"\n")
	if err := os.WriteFile(command, script, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALERT_EVENTS", events)
	logFile, err := os.Create(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	oldWriter := log.Writer()
	log.SetOutput(logFile)
	t.Cleanup(func() {
		log.SetOutput(oldWriter)
		logFile.Close()
	})
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /missing/fping
*** Alerts ***
to = |%s
from = alerts@example.net
edgetrigger = yes
+ loss
type = loss
pattern = >0%%
comment = loss
+ unknown
type = rtt
pattern = ==U
comment = unknown
*** Targets ***
probe = FPing
nomasterpoll = yes
slaves = agent1 agent2
alerts = loss,unknown
+ remote
host = localhost
`, filepath.Join(dir, "data"), command)
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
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
	secrets := make([]string, 2)
	for i := range secrets {
		secrets[i] = filepath.Join(dir, fmt.Sprintf("secret%d", i))
		if err := os.WriteFile(secrets[i], []byte(fmt.Sprintf("secret%d\n", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reserved.Addr().String()
	reserved.Close()
	cfg.SmokeMaster = &SmokeMasterConfig{Listen: address, AllowProtocol2HTTP: true, Senders: []SmokeMasterSender{
		{Name: "agent1", SecretFile: secrets[0]}, {Name: "agent2", SecretFile: secrets[1]},
	}}
	cfg.DashboardOutput = ""
	ctx, cancel := context.WithCancel(context.Background())
	done, ready := make(chan error, 1), make(chan struct{})
	go func() { done <- RunReady(ctx, nil, cfg, func() { close(ready) }) }()
	defer func() {
		if done == nil {
			return
		}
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
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	post := func(sender, secret, data string) {
		t.Helper()
		mac := hmac.New(md5.New, []byte(secret))
		_, _ = mac.Write([]byte(data))
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for _, field := range [][2]string{{"slave", sender}, {"protocol", "2"}, {"config_time", "0"},
			{"key", hex.EncodeToString(mac.Sum(nil))}, {"data", data}} {
			if err := writer.WriteField(field[0], field[1]); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		response, err := client.Post("http://"+address+"/smokeping", writer.FormDataContentType(), &body)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("receiver status: %d %s (%v)", response.StatusCode, raw, err)
		}
	}
	ts := time.Now().Unix() - 10
	waitEvents := func(count int) []byte {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			raw, err := os.ReadFile(events)
			if err == nil && strings.Count(string(raw), "\n") == count {
				return raw
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected %d asynchronous notifications: %s (%v)", count, raw, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	lost := fmt.Sprintf("/remote\t%d\tU:1:U:U", ts)
	post("agent1", "secret0", lost)
	waitEvents(2)
	post("agent2", "secret1", lost)
	waitEvents(4)
	post("agent1", "secret0", lost)
	post("agent1", "secret0", fmt.Sprintf("/remote\t%d\tU:0:0.005:0.005", ts+1))
	post("agent1", "secret0", fmt.Sprintf("/remote\t%d\tU:U:U:U", ts+2))
	raw := waitEvents(7)
	want := []string{
		"loss|remote [from agent1]|loss: 100%|rtt: U|1",
		"unknown|remote [from agent1]|loss: 100%|rtt: U|1",
		"loss|remote [from agent2]|loss: 100%|rtt: U|1",
		"unknown|remote [from agent2]|loss: 100%|rtt: U|1",
		"loss|remote [from agent1]|loss: 0%|rtt: 5ms|0",
		"unknown|remote [from agent1]|loss: 0%|rtt: 5ms|0",
		"unknown|remote [from agent1]|loss: U|rtt: U|1",
	}
	if got := strings.Split(strings.TrimSpace(string(raw)), "\n"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("remote notifications:\n%s", raw)
	}
	if err := os.WriteFile(command, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	clear := fmt.Sprintf("/remote\t%d\tU:0:0.005:0.005", ts+1)
	post("agent2", "secret1", clear)
	post("agent2", "secret1", clear)
	deadline := time.Now().Add(5 * time.Second)
	for {
		logs, err := os.ReadFile(logFile.Name())
		if err == nil && strings.Contains(string(logs), "queued delivery failed: alert \"loss\" command") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("notification failure was not logged: %s (%v)", logs, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Restart with failed jobs still on disk, then retry using the restored
	// notifier. The HTTP acknowledgements above did not depend on delivery.
	client.CloseIdleConnections()
	cancel()
	runErr := <-done
	done = nil
	if runErr != nil {
		t.Fatal(runErr)
	}
	if err := os.WriteFile(command, script, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	done, ready = make(chan error, 1), make(chan struct{})
	go func() { done <- RunReady(ctx, nil, cfg, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		done <- err
		t.Fatalf("restart: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("restart timeout")
	}
	raw = waitEvents(9)
	if !strings.HasSuffix(string(raw), "loss|remote [from agent2]|loss: 0%|rtt: 5ms|0\nunknown|remote [from agent2]|loss: 0%|rtt: 5ms|0\n") {
		t.Fatalf("restart lost queued clear notifications: %s", raw)
	}
	post("agent2", "secret1", clear)
	// A new healthy sample must also retain the cleared edge across restart.
	post("agent2", "secret1", fmt.Sprintf("/remote\t%d\tU:0:0.005:0.005", ts+2))
	waitEvents(9)
	client.CloseIdleConnections()
	cancel()
	runErr = <-done
	done = nil
	if runErr != nil {
		t.Fatal(runErr)
	}
	cfg.SmokeRemoteAlerts = nil
	if err := RunReady(context.Background(), nil, cfg, nil); err == nil ||
		!strings.Contains(err.Error(), "durable alert state exists for disabled alerts") {
		t.Fatalf("disabling durable alerts silently discarded state: %v", err)
	}
}

func TestRemoteDashboardSuppressesJournalReplay(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: command,
		Filename: filepath.Join(dir, "remote.rrd"), Step: 10, Pings: 1, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	dashboard, err := web.NewDashboard(10)
	if err != nil {
		t.Fatal(err)
	}
	source := "remote~agent1"
	dashboard.ConfigureTargets([]web.Target{{Source: source, Host: "host", Name: "remote", Groups: []string{"targets"}}})
	dashboard.ConfigureGroupPlots([]web.GroupPlot{{Source: source, Name: "targets", Field: "median"}})
	displayed := make(map[string]int64)
	calls := 0
	master, err := smokeping.NewMaster(smokeping.MasterConfig{SlaveName: "agent1", Secret: []byte("secret"), AllowProtocol2HTTP: true,
		JournalFile: filepath.Join(dir, "journal"), Targets: map[string]*rrd.SmokeOutput{"remote": store},
		Pings: map[string]int{"remote": 1}, DurableUpdate: func(_ string, timestamp int64, values []string) error {
			calls++
			if err := emitRemoteLive(dashboard, displayed, source, "host", timestamp, values); err != nil {
				return err
			}
			if calls == 1 {
				return errors.New("injected crash before receiver checkpoint")
			}
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Unix() - 10
	data := fmt.Sprintf("/remote\t%d\tU:0:0.005:0.005", ts)
	post := func() int {
		t.Helper()
		mac := hmac.New(md5.New, []byte("secret"))
		_, _ = mac.Write([]byte(data))
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for _, field := range [][2]string{{"slave", "agent1"}, {"protocol", "2"}, {"config_time", "0"},
			{"key", hex.EncodeToString(mac.Sum(nil))}, {"data", data}} {
			if err := writer.WriteField(field[0], field[1]); err != nil {
				t.Fatal(err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, "/smokeping", &body)
		request.Header.Set("Content-Type", writer.FormDataContentType())
		response := httptest.NewRecorder()
		master.ServeHTTP(response, request)
		return response.Code
	}
	if status := post(); status != http.StatusConflict {
		t.Fatalf("interrupted callback: %d", status)
	}
	if status := post(); status != http.StatusOK || calls != 2 {
		t.Fatalf("replayed callback: status=%d calls=%d", status, calls)
	}
	response := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/group?source="+source+"&group=targets", nil))
	if response.Code != http.StatusOK || strings.Count(response.Body.String(), `<circle cx=`) != 1 {
		t.Fatalf("dashboard repeated replayed sample: %d %s", response.Code, response.Body.String())
	}
}
