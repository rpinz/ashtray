package smokeping

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/rrd"
)

func TestSenderAssignmentsHTTPS(t *testing.T) {
	cfg := slaveFixture(t, "")
	master := &Master{senders: map[string]*Master{
		"agent1": {name: "agent1", secret: []byte("secret"), pings: map[string]int{"site/z": 5, "site/a": 3}},
		"agent2": {name: "agent2", secret: []byte("other"), pings: map[string]int{"private": 1}},
	}}
	server := httptest.NewTLSServer(master)
	defer server.Close()
	got, err := fetchSenderAssignments(context.Background(), server.Client(), server.URL+"/smokeping", "agent1", cfg.SecretFile)
	want := []SenderAssignment{{Path: "site/a", Pings: 3}, {Path: "site/z", Pings: 5}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("assignments = %+v, %v", got, err)
	}
	for _, tc := range []struct {
		name, url, sender, secret string
	}{
		{"wrong sender", server.URL + "/smokeping", "agent2", cfg.SecretFile},
		{"unknown sender", server.URL + "/smokeping", "unknown", cfg.SecretFile},
		{"unencrypted", "http://example.test/smokeping", "agent1", cfg.SecretFile},
		{"wrong endpoint", server.URL + "/other", "agent1", cfg.SecretFile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := fetchSenderAssignments(context.Background(), server.Client(), tc.url, tc.sender, tc.secret); err == nil {
				t.Fatal("invalid request accepted")
			}
		})
	}
	if _, err := FetchSenderAssignments(context.Background(), server.URL+"/smokeping", "agent1", cfg.SecretFile); err == nil {
		t.Fatal("untrusted HTTPS certificate accepted")
	}
}

func TestSenderWebProxyFilterConfigIsCopied(t *testing.T) {
	options := &SenderWebProxyFilterConfig{MoreHosts: []string{"localhost:80"}}
	master, err := NewMaster(MasterConfig{
		SlaveName: "agent1", Secret: []byte("secret"),
		Targets:      map[string]*rrd.SmokeOutput{"site": {}},
		Pings:        map[string]int{"site": 3},
		ProbeConfigs: map[string]*SenderProbeConfig{"site": {WebProxyFilter: options}},
	})
	if err != nil {
		t.Fatal(err)
	}
	options.MoreHosts[0] = "changed"
	if got := master.probeConfigs["site"].WebProxyFilter.MoreHosts[0]; got != "localhost:80" {
		t.Fatalf("receiver configuration changed with caller input: %q", got)
	}
}

func TestSenderAssignmentsRejectInvalidResponses(t *testing.T) {
	cfg := slaveFixture(t, "")
	for _, kind := range []string{"tampered", "nonce", "sender", "duplicate", "bad-path", "bad-pings", "malformed", "remote-command", "redirect"} {
		t.Run(kind, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if kind == "redirect" {
					http.Redirect(w, r, "/smokeping/assignments", http.StatusFound)
					return
				}
				var request assignmentRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				result := assignmentResponse{Version: 1, Sender: request.Sender, Nonce: request.Nonce, Targets: []SenderAssignment{{Path: "site/router", Pings: 3}}}
				switch kind {
				case "nonce":
					result.Nonce = strings.Repeat("0", 64)
				case "sender":
					result.Sender = "another"
				case "duplicate":
					result.Targets = append(result.Targets, result.Targets[0])
				case "bad-path":
					result.Targets[0].Path = "../other"
				case "bad-pings":
					result.Targets[0].Pings = 0
				}
				data, err := json.Marshal(result)
				if err != nil {
					t.Error(err)
					return
				}
				if kind == "malformed" {
					data = []byte("{")
				}
				if kind == "remote-command" {
					data = []byte(fmt.Sprintf(`{"version":1,"sender":%q,"nonce":%q,"targets":[{"path":"site/router","pings":3,"config":{"Host":"localhost","Probe":"FPing","binary":"/bin/sh"}}]}`, request.Sender, request.Nonce))
				}
				mac := assignmentMAC([]byte("secret"), "ashtray-assignments-response-v1\x00", data)
				if kind == "tampered" {
					data = append(data, ' ')
				}
				w.Header().Set("X-Ashtray-MAC", hex.EncodeToString(mac))
				_, _ = w.Write(data)
			}))
			defer server.Close()
			client := server.Client()
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			if _, err := fetchSenderAssignments(context.Background(), client, server.URL+"/smokeping", "agent1", cfg.SecretFile); err == nil {
				t.Fatal("invalid response accepted")
			}
		})
	}
}

func TestSenderAssignmentsRejectIncompatibleSpool(t *testing.T) {
	cfg := slaveFixture(t, "https://example.test/smokeping")
	spool := `{"version":1,"master":"https://example.test/smokeping","name":"agent1","records":[{"path":"site/router","host":"example.com","time":1700000000,"values":["U","1","0.02","0.01","0.02","U"]}]}`
	path := filepath.Join(cfg.CacheDir, "ashtray-smokeping-slave.spool")
	if err := os.WriteFile(path, []byte(spool), 0600); err != nil {
		t.Fatal(err)
	}
	cfg.Targets = map[string]SlaveTarget{"other": {Path: "site/other", Host: "example.com", Pings: 3}}
	if _, err := NewSlaveOutput(context.Background(), cfg); err == nil {
		t.Fatal("incompatible queued target accepted")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != spool {
		t.Fatalf("queued spool modified: %s (%v)", data, err)
	}
}
