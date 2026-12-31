package smokeping

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func slaveFixture(t *testing.T, master string) SlaveConfig {
	t.Helper()
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return SlaveConfig{
		MasterURL: master, SlaveName: "agent1", SecretFile: secret, CacheDir: dir, AllowProtocol2HTTP: true,
		Targets: map[string]SlaveTarget{"source": {Path: "site/router", Host: "example.com", Pings: 3}},
	}
}

func slaveSample(ts float64) message.Message {
	return message.Message{Type: "fping", Source: "source", TS: ts, Data: []map[string]any{
		{"host": "example.com", "cnt": 3, "loss": 1.0 / 3, "data": []float64{10, 20}},
	}}
}

func TestSlaveTimestampSurvivesAcknowledgementAndRestart(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("OK"))
	}))
	defer server.Close()
	cfg := slaveFixture(t, server.URL)
	output, err := NewSlaveOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := output.Emit(slaveSample(1700000000)); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewSlaveOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if ts, ok := restarted.LastTimestamp("source"); !ok || ts != 1700000000 || len(restarted.spool.Records) != 0 {
		t.Fatalf("lost acknowledged timestamp: %d %v %+v", ts, ok, restarted.spool)
	}
	for _, ts := range []float64{1700000000, 1699999999} {
		if err := restarted.Emit(slaveSample(ts)); err == nil {
			t.Errorf("accepted out-of-order sample %v", ts)
		}
	}
	if err := restarted.Emit(slaveSample(1700000001)); err != nil {
		t.Fatal(err)
	}
}

func TestSlaveReadsLegacySpoolTimestamp(t *testing.T) {
	cfg := slaveFixture(t, "http://localhost")
	old := slaveSpool{Version: 1, Master: cfg.MasterURL, Name: cfg.SlaveName, Records: []slaveRecord{
		{Path: "site/router", Host: "example.com", Time: 1700000000, Values: []string{"U", "1", "0.02", "0.01", "0.02", "U"}},
	}}
	data, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.CacheDir, "ashtray-smokeping-slave.spool"), data, 0600); err != nil {
		t.Fatal(err)
	}
	output, err := NewSlaveOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if ts, ok := output.LastTimestamp("source"); !ok || ts != 1700000000 {
		t.Fatalf("lost queued timestamp: %d %v", ts, ok)
	}
	old.Last = map[string]int64{"../bad": 1700000000}
	data, err = json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.CacheDir, "ashtray-smokeping-slave.spool"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSlaveOutput(context.Background(), cfg); err == nil {
		t.Fatal("accepted invalid stored timestamp")
	}
}

func TestSlaveSpoolsAndRetriesAfterRestart(t *testing.T) {
	var mu sync.Mutex
	var submissions []string
	fail := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse request: %v", err)
			w.WriteHeader(400)
			return
		}
		data := r.FormValue("data")
		mac := hmac.New(md5.New, []byte("secret"))
		mac.Write([]byte(data))
		if r.FormValue("slave") != "agent1" || r.FormValue("protocol") != "2" ||
			r.FormValue("config_time") != "9223372036854775807" ||
			r.FormValue("key") != hex.EncodeToString(mac.Sum(nil)) {
			t.Errorf("unexpected authenticated request: %v", r.Form)
		}
		mu.Lock()
		submissions = append(submissions, data)
		shouldFail := fail
		mu.Unlock()
		if shouldFail {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("OK\n"))
	}))
	defer server.Close()
	cfg := slaveFixture(t, server.URL)
	output, err := NewSlaveOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := output.Emit(slaveSample(1700000000)); err != nil {
		t.Fatal(err)
	}
	spool := filepath.Join(cfg.CacheDir, "ashtray-smokeping-slave.spool")
	info, err := os.Stat(spool)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("spool mode: %v %v", info, err)
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	restarted, err := NewSlaveOutput(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- restarted.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		restarted.mu.Lock()
		empty := len(restarted.spool.Records) == 0
		restarted.mu.Unlock()
		if empty {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("startup retry did not deliver backlog")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(submissions) != 2 || submissions[0] != "/site/router\t1700000000\tU:1:0.02:0.01:0.02:U" || submissions[1] != submissions[0] {
		t.Fatalf("unexpected submissions: %q", submissions)
	}
	reloaded, err := NewSlaveOutput(context.Background(), cfg)
	if err != nil || len(reloaded.spool.Records) != 0 {
		t.Fatalf("acknowledged spool was not cleared: %v", err)
	}
}

func TestSlaveRejectsUnsafeInputsAndResponses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("WARNING: not OK"))
	}))
	defer server.Close()
	cfg := slaveFixture(t, server.URL)
	output, err := NewSlaveOutput(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	if err := output.Emit(slaveSample(1700000000)); err != nil {
		t.Fatal(err)
	}
	if len(output.spool.Records) != 1 {
		t.Fatal("warning response incorrectly acknowledged")
	}
	other := cfg
	other.SlaveName = "other"
	if _, err := NewSlaveOutput(context.Background(), other); err == nil {
		t.Fatal("accepted spool for a different slave")
	}
	drift := cfg
	drift.Targets = map[string]SlaveTarget{"source": {Path: "site/router", Host: "changed.example", Pings: 3}}
	if _, err := NewSlaveOutput(context.Background(), drift); err == nil || !strings.Contains(err.Error(), "no longer matches") {
		t.Fatalf("accepted spool after target change: %v", err)
	}
	if err := os.Chmod(cfg.SecretFile, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSlaveOutput(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("accepted unsafe secret permissions: %v", err)
	}
}

func TestSlaveDoesNotFollowRedirects(t *testing.T) {
	redirected := make(chan struct{}, 1)
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected <- struct{}{}
		w.WriteHeader(http.StatusOK)
	}))
	defer destination.Close()
	master := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	defer master.Close()
	output, err := NewSlaveOutput(context.Background(), slaveFixture(t, master.URL))
	if err != nil {
		t.Fatal(err)
	}
	if err := output.Emit(slaveSample(1700000000)); err != nil {
		t.Fatal(err)
	}
	if len(output.spool.Records) != 1 {
		t.Fatal("redirect acknowledged queued update")
	}
	select {
	case <-redirected:
		t.Fatal("sender followed redirect")
	default:
	}
}
