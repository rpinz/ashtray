package smokeping

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/rrd"
)

func TestMasterWithGoSender(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "site", "router~agent1.rrd")
	store, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{BaseDir: dir, Command: command, Filename: path,
		Step: 10, Pings: 3, Archives: []string{"RRA:AVERAGE:0.5:1:100"}, CreateDirs: true})
	if err != nil {
		t.Fatal(err)
	}
	cfg := slaveFixture(t, "http://placeholder")
	var calls int
	var logs bytes.Buffer
	writer := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(writer) })
	master, err := NewMaster(MasterConfig{SlaveName: "agent1", SecretFile: cfg.SecretFile, AllowProtocol2HTTP: true,
		Targets: map[string]*rrd.SmokeOutput{"site/router": store}, Pings: map[string]int{"site/router": 3},
		OnUpdate: func(path string, timestamp int64, values []string) error {
			calls++
			return fmt.Errorf("live display unavailable")
		}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(master)
	defer server.Close()
	cfg.MasterURL = server.URL + "/smokeping"
	sender, err := NewSlaveOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Unix()
	if err := sender.Emit(slaveSample(float64(ts))); err != nil || len(sender.spool.Records) != 0 {
		t.Fatalf("sender update: %v, spool %+v", err, sender.spool)
	}
	if calls != 1 || !strings.Contains(logs.String(), "live display unavailable") {
		t.Fatalf("callback failure was not logged: calls=%d log=%q", calls, logs.String())
	}
	raw, err := exec.Command(command, "lastupdate", path).CombinedOutput()
	if err != nil || !strings.Contains(string(raw), "U 1 0.02 0.01 0.02 U") {
		t.Fatalf("master RRD: %s (%v)", raw, err)
	}
	data := fmt.Sprintf("/site/router\t%d\tU:1:0.02:0.01:0.02:U", ts)
	for _, tc := range []struct {
		name, data, secret string
		want               int
	}{
		{"duplicate", data, "secret", 200},
		{"bad-signature", data, "wrong", 401},
		{"unknown-target", strings.Replace(data, "site/router", "other", 1), "secret", 400},
		{"conflicting", strings.Replace(data, "0.02:0.01", "0.03:0.01", 1), "secret", 409},
		{"older", fmt.Sprintf("/site/router\t%d\tU:1:0.02:0.01:0.02:U", ts-1), "secret", 409},
		{"empty", "", "secret", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := masterRequest(t, server.URL+"/smokeping", tc.data, tc.secret)
			if response != tc.want {
				t.Fatalf("status %d, want %d", response, tc.want)
			}
		})
	}
	if calls != 1 {
		t.Fatalf("callback fired again for retry or rejected update: %d", calls)
	}
}

func masterRequest(t *testing.T, url, data, secret string) int {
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
	response, err := http.Post(url, writer.FormDataContentType(), &body)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	return response.StatusCode
}

func TestMasterRejectsMalformedRequests(t *testing.T) {
	master := &Master{name: "agent1", secret: []byte("secret"), pings: map[string]int{"site/router": 3}, allowProtocol2HTTP: true}
	data := "/site/router\t1700000000\tU:1:0.02:0.01:0.02:U"
	mac := hmac.New(md5.New, master.secret)
	_, _ = mac.Write([]byte(data))
	key := hex.EncodeToString(mac.Sum(nil))
	valid := [][2]string{{"slave", "agent1"}, {"protocol", "2"}, {"config_time", "0"}, {"key", key}, {"data", data}}
	for _, tc := range []struct {
		name   string
		fields [][2]string
		want   int
	}{
		{"duplicate", append(append([][2]string(nil), valid...), [2]string{"slave", "agent1"}), http.StatusBadRequest},
		{"unknown-field", append(append([][2]string(nil), valid...), [2]string{"extra", "value"}), http.StatusBadRequest},
		{"missing-field", valid[:4], http.StatusUnauthorized},
		{"wrong-sender", [][2]string{{"slave", "other"}, {"protocol", "2"}, {"config_time", "0"}, {"key", key}, {"data", data}}, http.StatusUnauthorized},
		{"wrong-protocol", [][2]string{{"slave", "agent1"}, {"protocol", "1"}, {"config_time", "0"}, {"key", key}, {"data", data}}, http.StatusUnauthorized},
		{"bad-config-time", [][2]string{{"slave", "agent1"}, {"protocol", "2"}, {"config_time", "invalid"}, {"key", key}, {"data", data}}, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			for _, field := range tc.fields {
				if err := writer.WriteField(field[0], field[1]); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/smokeping", &body)
			req.Header.Set("Content-Type", writer.FormDataContentType())
			response := httptest.NewRecorder()
			master.ServeHTTP(response, req)
			if response.Code != tc.want {
				t.Fatalf("status %d, want %d", response.Code, tc.want)
			}
		})
	}
}

func TestMasterRejectsInvalidUpdates(t *testing.T) {
	master := &Master{pings: map[string]int{"site/router": 3}}
	valid := "/site/router\t1700000000\tU:1:0.02:0.01:0.02:U"
	for _, data := range []string{
		"", strings.Repeat(valid+"\n", 10000), valid + "\n" + valid,
		valid + "\n" + strings.Replace(valid, "1700000000", "1699999999", 1),
		strings.Replace(valid, ":1:", ":4:", 1),
		strings.Replace(valid, "0.02", "NaN", 1),
		strings.Replace(valid, "/site/router", "/unknown", 1),
		strings.Replace(valid, "0.02:U", "0.02", 1),
		strings.Replace(valid, "1700000000", fmt.Sprint(time.Now().Add(time.Hour).Unix()), 1),
	} {
		if _, err := master.parseUpdates(data); err == nil {
			t.Fatalf("accepted invalid update %q", data[:min(len(data), 100)])
		}
	}
}

func TestMasterPreflightsBatchBeforeWriting(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	newPath, existingPath := filepath.Join(dir, "new.rrd"), filepath.Join(dir, "existing.rrd")
	newStore, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: command, Filename: newPath, Step: 10, Pings: 1, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	existingStore, err := rrd.NewSmoke(context.Background(), rrd.SmokeConfig{Command: command, Filename: existingPath, Step: 10, Pings: 1, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Unix() - 10
	if err := existingStore.UpdateRaw(ts, []string{"U", "0", "0.01", "0.01"}); err != nil {
		t.Fatal(err)
	}
	master, err := NewMaster(MasterConfig{SlaveName: "agent1", Secret: []byte("secret"), AllowProtocol2HTTP: true,
		Targets: map[string]*rrd.SmokeOutput{"new": newStore, "existing": existingStore},
		Pings:   map[string]int{"new": 1, "existing": 1}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(master)
	defer server.Close()
	for _, later := range []string{
		fmt.Sprintf("/existing\t%d\tU:0:0.01:0.01", ts-1),
		fmt.Sprintf("/existing\t%d\tU:0:0.02:0.02", ts),
	} {
		data := fmt.Sprintf("/new\t%d\tU:0:0.01:0.01\n%s", ts+1, later)
		if status := masterRequest(t, server.URL+"/smokeping", data, "secret"); status != http.StatusConflict {
			t.Fatalf("status: %d", status)
		}
		if _, err := os.Stat(newPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("preflight failure wrote first target: %v", err)
		}
	}
}

func TestMasterGroupRejectsDuplicateIdentity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret")
	if err := os.WriteFile(path, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := MasterConfig{SlaveName: "agent1", SecretFile: path,
		Targets: map[string]*rrd.SmokeOutput{"site/router": {}}, Pings: map[string]int{"site/router": 3}}
	if _, err := NewMasterGroup(nil); err == nil {
		t.Fatal("accepted empty sender list")
	}
	if _, err := NewMasterGroup([]MasterConfig{cfg, cfg}); err == nil {
		t.Fatal("accepted duplicate sender")
	}
}
