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
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSmokePingRemoteOnlyTarget(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	path, secret := filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
MAX 0.5 1 100
*** Probes ***
+ FPing
binary = /missing/fping
*** Targets ***
probe = FPing
slaves = agent1
nomasterpoll = yes
+ remote
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil || len(cfg.Probes) != 0 || len(cfg.SmokeTargets) != 1 {
		t.Fatalf("master config: probes=%d targets=%d err=%v", len(cfg.Probes), len(cfg.SmokeTargets), err)
	}
	sender, err := LoadSmokePingSenderConfig(dir, path, nil, "agent1")
	if err != nil || len(sender.Probes) != 1 {
		t.Fatalf("sender must poll remote-only target: %d (%v)", len(sender.Probes), err)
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
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	submit := func(data, secret string) int {
		t.Helper()
		mac := hmac.New(md5.New, []byte(secret))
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
		response, err := client.Post("http://"+address+"/smokeping", writer.FormDataContentType(), &body)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		return response.StatusCode
	}
	nav := func() string {
		t.Helper()
		response, err := client.Get("http://" + dashboard.Addr().String() + "/fragments/navigation")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("target navigation: %d %v", response.StatusCode, err)
		}
		return string(raw)
	}
	readyStatus := func() int {
		t.Helper()
		response, err := client.Get("http://" + dashboard.Addr().String() + "/readyz")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("readiness: %s", body)
		return response.StatusCode
	}
	if status := readyStatus(); status != http.StatusServiceUnavailable {
		t.Fatalf("unobserved receiver readiness: %d", status)
	}
	if body := nav(); !strings.Contains(body, "measurement freshness: unknown") {
		t.Fatalf("initial freshness: %s", body)
	}
	old := fmt.Sprintf("/remote\t%d\tU:0:0.005:0.005:0.005:0.005", time.Now().Unix()-100)
	if status := submit(old, "wrong"); status != http.StatusUnauthorized {
		t.Fatalf("invalid signature: %d", status)
	}
	if status := readyStatus(); status != http.StatusServiceUnavailable {
		t.Fatalf("unauthenticated update changed readiness: %d", status)
	}
	if status := submit(old, "secret"); status != http.StatusOK {
		t.Fatalf("old sample: %d", status)
	}
	if status := readyStatus(); status != http.StatusOK {
		t.Fatalf("observed receiver readiness: %d", status)
	}
	if body := nav(); !strings.Contains(body, "measurement freshness: unknown") {
		t.Fatalf("old sample changed initial freshness: %s", body)
	}
	ts := time.Now().Unix() - 10
	data := fmt.Sprintf("/remote\t%d\tU:0:0.005:0.005:0.005:0.005\n/remote\t%d\tU:0:U:0:0:0\n/remote\t%d\tU:0:U:U:U:U", ts, ts+1, ts+2)
	if status := submit(data, "secret"); status != http.StatusOK {
		t.Fatalf("receiver status: %d", status)
	}
	if _, err := os.Stat(filepath.Join(dir, "data", "remote.rrd")); !os.IsNotExist(err) {
		t.Fatalf("local RRD unexpectedly exists: %v", err)
	}
	response, err := client.Get("http://" + dashboard.Addr().String() + "/fragments/navigation")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(raw), "agent1 live") ||
		!strings.Contains(string(raw), "agent1: latest sample") || !strings.Contains(string(raw), "measurement freshness: fresh") || strings.Contains(string(raw), "agent1 history") {
		t.Fatalf("remote target navigation: %d %s (%v)", response.StatusCode, raw, err)
	}
	query := url.Values{"source": {smokeSourceID("remote") + "~agent1"}, "group": {"targets"}}
	response, err = client.Get("http://" + dashboard.Addr().String() + "/group?" + query.Encode())
	if err != nil {
		t.Fatal(err)
	}
	raw, err = io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || strings.Count(string(raw), `class="smoke-median"`) != 2 ||
		strings.Count(string(raw), `class="smoke-loss"`) != 3 || strings.Contains(string(raw), "History: smoke") {
		t.Fatalf("remote live display: %d %s (%v)", response.StatusCode, raw, err)
	}
}
