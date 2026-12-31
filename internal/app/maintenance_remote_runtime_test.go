package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestRemoteMaintenanceReceiverRuntimeRestartAndExpiry(t *testing.T) {
	rrdtool, err := exec.LookPath("rrdtool")
	if err != nil {
		t.Skip("rrdtool unavailable")
	}
	dir := t.TempDir()
	cfg := remoteMaintenanceFixture(t)
	source := smokeSourceID("site/a")
	cfg.RuntimeDir = dir
	cfg.Limit = 100
	cfg.SmokeTargets = map[string]smokeping.SlaveTarget{source: {Path: "site/a", Host: "192.0.2.1", Pings: 1}}
	cfg.SmokeTargetSlaves = map[string][]string{source: {"agent1"}}
	cfg.SmokeRRD = map[string]rrd.SmokeConfig{"rrd_" + source: {
		Command: rrdtool, Filename: filepath.Join(dir, "data", "site", "a.rrd"), Step: 1,
		Pings: 1, Archives: []string{"RRA:AVERAGE:0.5:1:100"}, CreateDirs: true,
	}}
	alert := cfg.SmokeRemoteAlerts[source]
	alert.Webhooks = []smokeping.AlertWebhookConfig{{URL: "https://127.0.0.1:1/one"}, {URL: "https://127.0.0.1:1/two"}}
	calls := filepath.Join(dir, "notifications")
	command, sendmail := filepath.Join(dir, "command"), filepath.Join(dir, "sendmail")
	if err := os.WriteFile(command, []byte(fmt.Sprintf("#!/bin/sh\nprintf 'command:%%s\\n' \"$6\" >> '%s'\n", calls)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sendmail, []byte(fmt.Sprintf("#!/bin/sh\ncat > /dev/null\nprintf 'email\\n' >> '%s'\n", calls)), 0700); err != nil {
		t.Fatal(err)
	}
	alert.Recipients = []smokeping.AlertRecipient{{Command: command}}
	alert.Target.Recipients = []smokeping.AlertRecipient{{Email: "ops@example.test"}}
	alert.From, alert.Sendmail = "alerts@example.test", sendmail
	pattern, err := smokeping.CompilePattern("loss", ">0%,>0%")
	if err != nil {
		t.Fatal(err)
	}
	detector := alert.Alerts["loss"]
	detector.Pattern = pattern
	alert.Alerts["loss"] = detector
	cfg.SmokeRemoteAlerts[source] = alert
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reservation.Addr().String()
	_ = reservation.Close()
	cfg.SmokeMaster = &SmokeMasterConfig{Listen: address, Senders: []SmokeMasterSender{{Name: "agent1", SecretFile: secret}}, AllowProtocol2HTTP: true}
	cfg.DashboardOutput = "vodka"
	auth := filepath.Join(dir, "auth")
	if err := os.WriteFile(auth, []byte("operator:password\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg.DashboardAuthFile = auth
	now := time.Now().UTC()
	end := now.Add(4 * time.Second)
	schedule := fmt.Sprintf(`{"enabled":true,"windows":[{"id":"w","start":%q,"end":%q,"targets":["site/a"],"senders":["agent1"],"action":"suppress-notifications"}]}`,
		now.Add(-time.Hour).Format(time.RFC3339Nano), end.Format(time.RFC3339Nano))
	path := filepath.Join(dir, "maintenance.json")
	if err := os.WriteFile(path, []byte(schedule), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	start := func() (string, func()) {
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
			t.Fatalf("receiver startup: %v", err)
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("receiver startup timeout")
		}
		return "http://" + listener.Addr().String(), func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("receiver stop: %v", err)
			}
		}
	}
	dashboard, stop := start()
	defer func() { stop() }()
	client := &http.Client{Timeout: 3 * time.Second, Transport: http.DefaultTransport.(*http.Transport).Clone()}
	defer client.CloseIdleConnections()
	for _, authenticated := range []bool{false, true} {
		req, _ := http.NewRequest(http.MethodGet, dashboard+"/maintenance", nil)
		if authenticated {
			req.SetBasicAuth("operator", "password")
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if !authenticated && res.StatusCode != http.StatusUnauthorized ||
			authenticated && (res.StatusCode != http.StatusOK || !bytes.Contains(body, []byte("Notification suppression scheduled"))) {
			t.Fatalf("maintenance status: %d %s", res.StatusCode, body)
		}
	}
	timestamp := time.Now().Unix() - 10
	record := fmt.Sprintf("/site/a\t%d\tU:1:U:U", timestamp-1)
	post := func() {
		t.Helper()
		mac := hmac.New(md5.New, []byte("secret"))
		_, _ = mac.Write([]byte(record))
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		for _, field := range [][2]string{{"slave", "agent1"}, {"protocol", "2"}, {"config_time", "0"},
			{"key", hex.EncodeToString(mac.Sum(nil))}, {"data", record}} {
			if err := writer.WriteField(field[0], field[1]); err != nil {
				t.Fatal(err)
			}
		}
		_ = writer.Close()
		res, err := client.Post("http://"+address+"/smokeping", writer.FormDataContentType(), &body)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("receiver response: %d %s", res.StatusCode, data)
		}
	}
	post()
	record = fmt.Sprintf("/site/a\t%d\tU:1:U:U", timestamp)
	post()
	statePath := smokeping.AlertStateFile(dir, "agent1", "site/a")
	type savedState struct {
		Last        int64
		Jobs        []json.RawMessage
		Maintenance struct{ Known, Active, Queued bool }
	}
	readState := func() savedState {
		t.Helper()
		data, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		var state savedState
		if err := json.Unmarshal(data, &state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	state := readState()
	if state.Last != timestamp || !state.Maintenance.Known || !state.Maintenance.Active ||
		state.Maintenance.Queued || len(state.Jobs) != 0 {
		t.Fatalf("suppressed detector state: %+v", state)
	}
	if _, err := os.Stat(calls); !os.IsNotExist(err) {
		t.Fatalf("suppressed recipients were invoked: %v", err)
	}
	stop()
	// A non-idempotent POST is not automatically retried on an old connection.
	client.CloseIdleConnections()
	stop = func() {}
	dashboard, stop = start()
	_ = dashboard
	post()
	state = readState()
	if len(state.Jobs) != 0 || state.Last != timestamp {
		t.Fatalf("restart replay queued duplicate: %+v", state)
	}
	deadline := end.Add(4 * time.Second)
	for {
		state = readState()
		if state.Maintenance.Queued && len(state.Jobs) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expiry did not durably enqueue a raise: %+v", state)
		}
		time.Sleep(20 * time.Millisecond)
	}
	received, err := os.ReadFile(calls)
	if err != nil || string(received) != "command:1\nemail\n" {
		t.Fatalf("receiver recipient fanout: %q, %v", received, err)
	}
}
