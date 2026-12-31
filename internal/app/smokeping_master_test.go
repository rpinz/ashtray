package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingMasterRuntime(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	ping := filepath.Join(dir, "fping")
	if err := os.WriteFile(ping, []byte("#!/bin/sh\nprintf 'localhost : 5\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
*** Slaves ***
secrets = unused
+ agent1
display_name = First
color = aabbcc
+ agent2
display_name = Second
color = 112233
++ override
Probes.FPing.offset = 50%%
Probes.FPing.step = 20
*** Targets ***
probe = FPing
slaves = agent1
+ local
host = localhost
slaves = agent1 agent2
+ other
host = localhost
`, filepath.Join(dir, "{data}"), ping)
	path, secret := filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	secret2 := filepath.Join(dir, "secret2")
	if err := os.WriteFile(secret2, []byte("other-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	senderCfg, err := LoadSmokePingSenderConfig(dir, path, nil, "agent2")
	if err != nil || len(senderCfg.SmokeTargets) != 1 || senderCfg.SmokeTargets[smokeSourceID("local")].Path != "local" {
		t.Fatalf("sender target selection: %+v (%v)", senderCfg.SmokeTargets, err)
	}
	if _, err := LoadSmokePingSenderConfig(dir, path, nil, "unassigned"); err == nil {
		t.Fatal("sender with no assigned targets was accepted")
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
	cfg.SmokeMaster = &SmokeMasterConfig{Listen: address, Senders: []SmokeMasterSender{{Name: "agent1", SecretFile: secret, Color: "aabbcc"}, {Name: "agent2", SecretFile: secret2, Color: "112233"}}, AllowProtocol2HTTP: true}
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
		t.Fatalf("master startup: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("master startup timeout")
	}
	ts := time.Now().Unix() - 60
	data := fmt.Sprintf("/local\t%d\tU:0:0.123:0.123\n/local\t%d\tU:0:0.123:0.123\n/local\t%d\tU:0:0.123:0.123", ts, ts+20, ts+40)
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	nonce := strings.Repeat("0", 64)
	assignmentMAC := hmac.New(sha256.New, []byte("other-secret"))
	_, _ = assignmentMAC.Write([]byte("ashtray-assignments-request-v1\x00agent2\x00" + nonce))
	request, err := json.Marshal(map[string]string{"sender": "agent2", "nonce": nonce, "mac": hex.EncodeToString(assignmentMAC.Sum(nil))})
	if err != nil {
		t.Fatal(err)
	}
	assignmentResponse, err := client.Post("http://"+address+"/smokeping/assignments", "application/json", bytes.NewReader(request))
	if err != nil {
		t.Fatal(err)
	}
	rawAssignments, err := io.ReadAll(assignmentResponse.Body)
	assignmentResponse.Body.Close()
	if err != nil || assignmentResponse.StatusCode != http.StatusOK {
		t.Fatalf("assignment request: %d %s %v", assignmentResponse.StatusCode, rawAssignments, err)
	}
	responseMAC := hmac.New(sha256.New, []byte("other-secret"))
	_, _ = responseMAC.Write([]byte("ashtray-assignments-response-v1\x00"))
	_, _ = responseMAC.Write(rawAssignments)
	if assignmentResponse.Header.Get("X-Ashtray-MAC") != hex.EncodeToString(responseMAC.Sum(nil)) {
		t.Fatal("assignment response signature mismatch")
	}
	var assigned struct {
		Targets []smokeping.SenderAssignment `json:"targets"`
	}
	if err := json.Unmarshal(rawAssignments, &assigned); err != nil || len(assigned.Targets) != 1 ||
		assigned.Targets[0].Path != "local" || assigned.Targets[0].Config == nil ||
		assigned.Targets[0].Config.Host != "localhost" || assigned.Targets[0].Config.Step != 20 || assigned.Targets[0].Config.Offset != "50%" ||
		bytes.Contains(rawAssignments, []byte(ping)) || bytes.Contains(rawAssignments, []byte("other-secret")) {
		t.Fatalf("unexpected sender-specific configuration: %s (%v)", rawAssignments, err)
	}
	post := func(sender, secret, data string) int {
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
		if _, err := io.Copy(io.Discard, response.Body); err != nil {
			response.Body.Close()
			t.Fatal(err)
		}
		response.Body.Close()
		return response.StatusCode
	}
	if status := post("agent2", "secret", data); status != http.StatusUnauthorized {
		t.Fatalf("sender accepted another sender's key: %d", status)
	}
	if status := post("agent1", "secret", data); status != http.StatusOK {
		t.Fatalf("agent1 status: %d", status)
	}
	if status := post("agent2", "other-secret", strings.ReplaceAll(data, "0.123", "0.456")); status != http.StatusOK {
		t.Fatalf("agent2 status: %d", status)
	}
	for _, name := range []string{"agent1", "agent2"} {
		info, err := os.Stat(filepath.Join(dir, "ashtray-smokeping-master-"+name+".journal"))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("private receiver journal %s: %v", name, err)
		}
	}
	lastRecord := fmt.Sprintf("/local\t%d\tU:0:0.123:0.123", ts+40)
	if status := post("agent1", "secret", lastRecord); status != http.StatusOK {
		t.Fatalf("duplicate retry status: %d", status)
	}
	otherData := strings.ReplaceAll(data, "/local", "/other")
	if status := post("agent2", "other-secret", otherData); status != http.StatusBadRequest {
		t.Fatalf("agent2 accepted unassigned target: %d", status)
	}
	if status := post("agent1", "secret", otherData); status != http.StatusOK {
		t.Fatalf("agent1 assigned target status: %d", status)
	}
	for _, entry := range [][2]string{{"agent1", "0.123"}, {"agent2", "0.456"}} {
		raw, err := exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "{data}", "local~"+entry[0]+".rrd")).CombinedOutput()
		if err != nil || !strings.Contains(string(raw), "U 0 "+entry[1]+" "+entry[1]) {
			t.Fatalf("remote RRD %s: %s (%v)", entry[0], raw, err)
		}
	}
	source := smokeSourceID("local")
	for _, name := range []string{"agent1", "agent2"} {
		group := url.Values{"source": {source + "~" + name}, "group": {"targets"}}
		response, err := client.Get("http://" + dashboard.Addr().String() + "/group?" + group.Encode())
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(raw), "["+name+"]") || strings.Count(string(raw), `class="smoke-median"`) != 3 {
			t.Fatalf("%s live dashboard: %d %s (%v)", name, response.StatusCode, raw, err)
		}
	}
	response, err := client.Get("http://" + dashboard.Addr().String() + "/fragments/live")
	if err != nil {
		t.Fatal(err)
	}
	page, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(page), "123.00 ms") || !strings.Contains(string(page), "456.00 ms") ||
		!strings.Contains(string(page), "--target-color: #aabbcc") || !strings.Contains(string(page), "--target-color: #112233") {
		t.Fatalf("remote live medians: %d %s (%v)", response.StatusCode, page, err)
	}
	query := url.Values{"source": {source + "~agent1"}, "host": {"localhost"}}
	response, err = client.Get("http://" + dashboard.Addr().String() + "/smoke-history?" + query.Encode())
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(bodyBytes), "History: localhost / agent1") || !strings.Contains(string(bodyBytes), `class="smoke-median"`) {
		t.Fatalf("remote history: status %d, body %s, error %v", response.StatusCode, bodyBytes, err)
	}
	query.Set("source", source+"~agent2")
	response, err = client.Get("http://" + dashboard.Addr().String() + "/smoke-history?" + query.Encode())
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, err = io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(bodyBytes), "History: localhost / agent2") || !strings.Contains(string(bodyBytes), `class="smoke-median"`) {
		t.Fatalf("second sender history: status %d, body %s, error %v", response.StatusCode, bodyBytes, err)
	}
	query.Set("host", "unknown")
	response, err = client.Get("http://" + dashboard.Addr().String() + "/smoke-history?" + query.Encode())
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown remote target status: %d", response.StatusCode)
	}
	query.Set("source", smokeSourceID("other")+"~agent2")
	query.Set("host", "localhost")
	response, err = client.Get("http://" + dashboard.Addr().String() + "/smoke-history?" + query.Encode())
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("unassigned remote history status: %d", response.StatusCode)
	}
	group := url.Values{"source": {source}, "group": {"targets"}}
	deadline := time.Now().Add(5 * time.Second)
	for {
		response, err = client.Get("http://" + dashboard.Addr().String() + "/group?" + group.Encode())
		if err != nil {
			t.Fatal(err)
		}
		bodyBytes, err = io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(bodyBytes), "History: agent1 smoke") && strings.Contains(string(bodyBytes), "History: agent2 smoke") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing remote history button: %s", bodyBytes)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
