package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestCoordinatedReceiverRuntimeRestartAndReplay(t *testing.T) {
	command, err := exec.LookPath("rrdtool")
	if err != nil {
		t.Skip("rrdtool unavailable")
	}
	dir := t.TempDir()
	cfg := maintenanceTestConfig()
	source := smokeSourceID("site/a")
	cfg.RuntimeDir, cfg.Limit = dir, 100
	cfg.SmokeTargets = map[string]smokeping.SlaveTarget{source: {Path: "site/a", Host: "192.0.2.1", Pings: 1}}
	cfg.SmokeTargetSlaves = map[string][]string{source: {"agent1"}}
	cfg.SmokeRRD = map[string]rrd.SmokeConfig{"rrd_" + source: {
		Command: command, Filename: filepath.Join(dir, "a.rrd"), Step: 1, Pings: 1,
		Archives: []string{"RRA:AVERAGE:0.5:1:100"},
	}}
	secret := strings.Repeat("x", 32)
	secretFile := filepath.Join(dir, "secret")
	if err := os.WriteFile(secretFile, []byte(secret), 0600); err != nil {
		t.Fatal(err)
	}
	certServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	cert := certServer.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(certServer.Certificate())
	certServer.Close()
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := reservation.Addr().String()
	_ = reservation.Close()
	cfg.SmokeMaster = &SmokeMasterConfig{Listen: address, Senders: []SmokeMasterSender{{Name: "agent1", SecretFile: secretFile}},
		TLS: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}}
	start := time.Now().UTC().Truncate(time.Second).Add(2 * time.Second)
	window := smokeping.ReceiverMaintenanceBarrierConfig{Sender: "agent1", Target: "site/a", Host: "192.0.2.1", Window: "window",
		Start: start, End: start.Add(3 * time.Second), Generation: 1}
	schedule := fmt.Sprintf(`{"enabled":true,"windows":[{"id":"window","start":%q,"end":%q,"targets":["site/a"],"senders":["agent1"],"action":"pause-measurements"}]}`,
		window.Start.Format(time.RFC3339Nano), window.End.Format(time.RFC3339Nano))
	path := filepath.Join(dir, "schedule")
	if err := os.WriteFile(path, []byte(schedule), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASHTRAY_MAINTENANCE_FILE", path)
	t.Setenv("ASHTRAY_COORDINATED_RECEIVER_MAINTENANCE", "1")
	open := func() func() {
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
		return func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("receiver shutdown: %v", err)
			}
		}
	}
	stop := open()
	defer func() { stop() }()
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}}
	defer client.CloseIdleConnections()
	url := "https://" + address + "/smokeping"
	post := func(timestamp int64, generation bool) int {
		t.Helper()
		data := fmt.Sprintf("/site/a\t%d\tU:0:0.01:0.01", timestamp)
		var sum []byte
		protocol := "2"
		if generation {
			mac := hmac.New(sha256.New, []byte(secret))
			_, _ = mac.Write([]byte("ashtray-maintenance-sample-v1\x00agent1\x001\x00" + data))
			sum, protocol = mac.Sum(nil), "3"
		} else {
			mac := hmac.New(md5.New, []byte(secret))
			_, _ = mac.Write([]byte(data))
			sum = mac.Sum(nil)
		}
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		fields := [][2]string{{"slave", "agent1"}, {"protocol", protocol}, {"config_time", "0"},
			{"key", hex.EncodeToString(sum)}, {"data", data}}
		if generation {
			fields = append(fields, [2]string{"generation", "1"})
		}
		for _, field := range fields {
			if err := writer.WriteField(field[0], field[1]); err != nil {
				t.Fatal(err)
			}
		}
		_ = writer.Close()
		response, err := client.Post(url, writer.FormDataContentType(), &body)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
		return response.StatusCode
	}
	old := time.Now().Unix() - 2
	if status := post(old, false); status != http.StatusOK {
		t.Fatalf("initial sample: %d", status)
	}
	time.Sleep(time.Until(window.Start) + 10*time.Millisecond)
	for _, action := range []string{"begin", "ack"} {
		if err := smokeping.SendMaintenanceControl(context.Background(), roots, url+"/maintenance", window, []byte(secret), action); err != nil {
			t.Fatal(err)
		}
	}
	if status := post(old, false); status != http.StatusConflict {
		t.Fatalf("old sample during pause: %d", status)
	}
	stop()
	client.CloseIdleConnections()
	stop = open()
	time.Sleep(time.Until(window.End.Add(time.Second)) + 10*time.Millisecond)
	if err := smokeping.SendMaintenanceControl(context.Background(), roots, url+"/maintenance", window, []byte(secret), "ready"); err != nil {
		t.Fatal(err)
	}
	if status := post(old, false); status != http.StatusConflict {
		t.Fatalf("old sample after restart: %d", status)
	}
	if status := post(old, true); status != http.StatusConflict {
		t.Fatalf("pre-window sample relabeled with new generation: %d", status)
	}
	if status := post(time.Now().Unix(), true); status != http.StatusOK {
		t.Fatalf("new generation sample: %d", status)
	}
}
