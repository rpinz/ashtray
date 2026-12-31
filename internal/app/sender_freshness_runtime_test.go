package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSenderSilenceRuntimeRaisesAndClears(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	events, notify := filepath.Join(dir, "events"), filepath.Join(dir, "notify")
	if err := os.WriteFile(notify, []byte("#!/bin/sh\nprintf '%s %s %s %s\\n' \"$1\" \"$2\" \"$3\" \"$4\" >> '"+events+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	path, secret := filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	config := fmt.Sprintf(`*** General ***
datadir = %s
sender_stale_after = 3
sender_silence_alert = yes
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /missing/fping
*** Alerts ***
to = |%s
from = alerts@example.invalid
+ loss
type = loss
pattern = >0%%
comment = packet loss
*** Targets ***
probe = FPing
slaves = agent1
nomasterpoll = yes
+ remote
host = localhost
`, filepath.Join(dir, "data"), notify)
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
	waitFor := func(want string) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for {
			data, err := os.ReadFile(events)
			if err == nil && strings.Contains(string(data), want) {
				return
			}
			if err != nil && !os.IsNotExist(err) || time.Now().After(deadline) {
				t.Fatalf("missing notification %q: %q (%v)", want, data, err)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitFor("sender-silence agent1 remote 1\n")
	data := fmt.Sprintf("/remote\t%d\tU:0:0.005:0.005", time.Now().Unix())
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
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Post("http://"+address+"/smokeping", writer.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("authenticated sample: %d", response.StatusCode)
	}
	waitFor("sender-silence agent1 remote 0\n")
}
