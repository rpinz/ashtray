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

func TestPublicStatusAcceptedReceiverSample(t *testing.T) {
	if _, err := os.Stat("/bin/rrdtool"); err != nil {
		t.Skip("rrdtool is required")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	config, secret, public := filepath.Join(dir, "config"), filepath.Join(dir, "secret"), filepath.Join(dir, "status")
	for path, data := range map[string]string{
		secret: "secret\n",
		public: `{"targets":[{"alias":"Remote service","target":"private/target","sender":"agent1","loss":{"warning":5,"critical":50},"entry_confirmations":1,"recovery_confirmations":1}]}`,
		config: fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = /missing/fping
*** Targets ***
probe = FPing
slaves = agent1
nomasterpoll = yes
+ private
++ target
host = localhost
`, filepath.Join(dir, "data")),
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ASHTRAY_PUBLIC_STATUS_CONFIG", public)
	cfg, err := LoadSmokePingConfig(dir, config)
	if err != nil {
		t.Fatal(err)
	}
	for name, store := range cfg.SmokeRRD {
		store.Command = "/bin/rrdtool"
		cfg.SmokeRRD[name] = store
	}
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reservation.Addr().String()
	reservation.Close()
	cfg.SmokeMaster = &SmokeMasterConfig{Listen: address, Senders: []SmokeMasterSender{{Name: "agent1", SecretFile: secret}}, AllowProtocol2HTTP: true}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done, ready := make(chan error, 1), make(chan struct{})
	go func() { done <- RunReady(ctx, listener, cfg, func() { close(ready) }) }()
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
	start := time.Now().Unix()
	for time.Now().Unix() <= start {
		time.Sleep(10 * time.Millisecond)
	}
	client := &http.Client{Timeout: 4 * time.Second}
	defer client.CloseIdleConnections()
	post := func(stamp int64) int {
		t.Helper()
		data := fmt.Sprintf("/private/target\t%d\tU:0:0.005:0.005", stamp)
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
		response, err := client.Post("http://"+address+"/smokeping", writer.FormDataContentType(), &body)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		response.Body.Close()
		return response.StatusCode
	}
	stamp := time.Now().Unix()
	if got := post(stamp); got != http.StatusOK {
		t.Fatalf("accepted receiver sample: %d", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		response, err := client.Get("http://" + listener.Addr().String() + "/status")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		text := string(body)
		if response.StatusCode != http.StatusOK || strings.Contains(text, "private/target") ||
			strings.Contains(text, "agent1") || strings.Contains(text, "localhost") {
			t.Fatalf("public receiver page leaked private data: %d %s", response.StatusCode, text)
		}
		if strings.Contains(text, "Status: <strong>healthy</strong>") &&
			strings.Contains(text, `aria-label="Latency over the last 24 hours`) &&
			strings.Contains(text, `aria-label="Loss over the last 24 hours`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("receiver status did not become healthy: %s", text)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0700)
	for time.Now().Unix() <= stamp {
		time.Sleep(10 * time.Millisecond)
	}
	if got := post(time.Now().Unix()); got != http.StatusConflict {
		t.Fatalf("journal failure was acknowledged: %d", got)
	}
	response, err := client.Get("http://" + listener.Addr().String() + "/status")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || !strings.Contains(string(body), "Status: <strong>unknown</strong>") {
		t.Fatalf("journal failure did not make status unknown: %s (%v)", body, err)
	}
}
