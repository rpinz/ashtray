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

func TestSmokePingReceiverRawLogs(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /missing/fping
*** Targets ***
probe = FPing
nomasterpoll = yes
slaves = agent1 agent2
+ site
++ router
host = localhost
rawlog = %%F
++ other
host = localhost
`, filepath.Join(dir, "{data}"))
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Probes) != 0 || len(cfg.SmokeRawLogs) != 0 || len(cfg.SmokeRemoteRawLogs) != 1 {
		t.Fatalf("remote-only raw logs not configured: %+v", cfg)
	}
	for name, store := range cfg.SmokeRRD {
		store.Command = rrdtool
		cfg.SmokeRRD[name] = store
	}
	cfg.DashboardOutput = ""
	cfg.SmokeMaster = &SmokeMasterConfig{AllowProtocol2HTTP: true}
	for _, name := range []string{"agent1", "agent2"} {
		secret := filepath.Join(dir, name+".secret")
		if err := os.WriteFile(secret, []byte(name+"-secret\n"), 0600); err != nil {
			t.Fatal(err)
		}
		cfg.SmokeMaster.Senders = append(cfg.SmokeMaster.Senders, SmokeMasterSender{Name: name, SecretFile: secret})
	}
	start := func() (string, func()) {
		t.Helper()
		reserved, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := reserved.Addr().String()
		if err := reserved.Close(); err != nil {
			t.Fatal(err)
		}
		cfg.SmokeMaster.Listen = address
		ctx, cancel := context.WithCancel(context.Background())
		done, ready := make(chan error, 1), make(chan struct{})
		go func() { done <- RunReady(ctx, nil, cfg, func() { close(ready) }) }()
		stopped := false
		stop := func() {
			if stopped {
				return
			}
			stopped = true
			cancel()
			if err := <-done; err != nil {
				t.Errorf("receiver shutdown: %v", err)
			}
		}
		t.Cleanup(stop)
		select {
		case <-ready:
		case err := <-done:
			done <- err
			t.Fatalf("receiver startup: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("receiver startup timed out")
		}
		return "http://" + address + "/smokeping", stop
	}
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	post := func(endpoint, sender, secret, data string, want int) {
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
		response, err := client.Post(endpoint, writer.FormDataContentType(), &body)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != want {
			t.Fatalf("receiver response: %d %s (%v), want %d", response.StatusCode, raw, err, want)
		}
	}
	stamp := time.Now().Add(-time.Minute).Truncate(time.Minute).Unix()
	data := fmt.Sprintf("/site/router\t%d\tU:0:0.123000:0.123000", stamp)
	filename := func(sender string) string {
		return filepath.Join(dir, "{data}", "site", "router~"+sender+"."+time.Unix(stamp, 0).Local().Format("2006-01-02")+".csv")
	}
	checkLog := func(sender string, fields []string) {
		t.Helper()
		content, err := os.ReadFile(filename(sender))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(content)), "\n")
		if len(lines) != len(fields) || strings.Contains(string(content), "interrupted-private") {
			t.Fatalf("wrong %s log count: %s", sender, content)
		}
		for i, fields := range fields {
			if !strings.HasSuffix(lines[i], "\t"+fields) {
				t.Fatalf("changed %s raw values: %s", sender, lines[i])
			}
		}
	}
	endpoint, stop := start()
	post(endpoint, "agent2", "agent1-secret", data, http.StatusUnauthorized)
	for range 2 {
		post(endpoint, "agent1", "agent1-secret", data, http.StatusOK)
	}
	post(endpoint, "agent2", "agent2-secret", strings.ReplaceAll(data, "0.123000", "0.456000"), http.StatusOK)
	checkLog("agent1", []string{"U\t0\t0.123000\t0.123000"})
	checkLog("agent2", []string{"U\t0\t0.456000\t0.456000"})
	if err := os.Rename(filename("agent1"), filename("agent1")+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filename("agent1"), 0750); err != nil {
		t.Fatal(err)
	}
	pending := fmt.Sprintf("/site/router\t%d\tU:U:U:U", stamp+1)
	post(endpoint, "agent1", "agent1-secret", pending, http.StatusConflict)
	journal, err := os.ReadFile(filepath.Join(dir, "ashtray-smokeping-master-agent1.journal"))
	if err != nil || strings.Count(string(journal), "\n") != 1 {
		t.Fatalf("failed rawlog was checkpointed: %s (%v)", journal, err)
	}
	client.CloseIdleConnections()
	stop()
	rawConfigs := cfg.SmokeRemoteRawLogs
	cfg.SmokeRemoteRawLogs = nil
	endpoint, stop = start()
	post(endpoint, "agent1", "agent1-secret", pending, http.StatusConflict)
	client.CloseIdleConnections()
	stop()
	cfg.SmokeRemoteRawLogs = rawConfigs
	endpoint, _ = start()
	post(endpoint, "agent1", "agent1-secret", pending, http.StatusConflict)
	if err := os.Remove(filename("agent1")); err != nil {
		t.Fatal(err)
	}
	previous, err := os.ReadFile(filename("agent1") + ".saved")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename("agent1")+".saved", append(previous, []byte("interrupted-private")...), 0640); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filename("agent1")+".saved", filename("agent1")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		post(endpoint, "agent1", "agent1-secret", pending, http.StatusOK)
	}
	checkLog("agent1", []string{"U\t0\t0.123000\t0.123000", "U\tU\tU\tU"})
	checkLog("agent2", []string{"U\t0\t0.456000\t0.456000"})
	post(endpoint, "agent1", "agent1-secret", strings.ReplaceAll(data, "/site/router", "/site/other"), http.StatusOK)
	logs, err := filepath.Glob(filepath.Join(dir, "{data}", "site", "other*.csv"))
	if err != nil || len(logs) != 0 {
		t.Fatalf("rawlog inherited by another target: %v (%v)", logs, err)
	}
}
