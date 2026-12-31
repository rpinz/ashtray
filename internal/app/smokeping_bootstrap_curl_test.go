package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingCurlBootstrapRealHTTP(t *testing.T) {
	binary, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl unavailable")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sender-path" || r.URL.Query().Get("token") != "sender-only" {
			t.Errorf("wrong local URL requested: %s", r.URL)
		}
		_, _ = fmt.Fprintln(w, "ready")
	}))
	defer server.Close()
	for _, probeName := range []string{"Curl", "AnotherCurl"} {
		t.Run(probeName, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "sender")
			text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ %s
binary = %s
*** Targets ***
probe = %s
+ site
host = placeholder
urlformat = http://%%host%%/sender-path?token=sender-only
timeout = 2
fail_on_http_error = yes
`, filepath.Join(dir, "data"), probeName, binary, probeName)
			if err := os.WriteFile(path, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
			assignments := []smokeping.SenderAssignment{{Path: "site", Pings: 1, Config: &smokeping.SenderProbeConfig{
				Host: strings.TrimPrefix(server.URL, "http://"), Probe: probeName, Step: 30,
			}}}
			cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
			if err != nil {
				t.Fatal(err)
			}
			if err := PreflightProbes(context.Background(), cfg); err != nil {
				t.Fatal(err)
			}
			msg, err := cfg.SmokeCurlProbes[0].Once(context.Background())
			if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
				t.Fatalf("real Curl bootstrap result: %+v (%v)", msg, err)
			}
		})
	}
}

func TestSmokePingCurlBootstrapKeepsTransferSettingsLocal(t *testing.T) {
	for _, probeName := range []string{"Curl", "AnotherCurl"} {
		t.Run(probeName, func(t *testing.T) {
			dir := t.TempDir()
			binary := filepath.Join(dir, "curl")
			timing := "Time: 0.005 DNS time: 0.000 Redirect time: 0.000"
			transfer := "expect = ready\nrequire_zero_status = yes\n"
			if probeName == "AnotherCurl" {
				timing = "Total: 0.005 DNS: 0.000 Redirect: 0.000 Connect: 0.001 Appconnect: 0.002 Pretransfert: 0.003 Starttransfert: 0.004"
				transfer = "write_out = time_connect\n"
			}
			if err := os.WriteFile(binary, []byte(fmt.Sprintf("#!/bin/sh\nprintf 'ready\\n%s\\n'\n", timing)), 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "receiver")
			text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ %s
binary = /bin/true
*** Targets ***
probe = %s
+ site
host = receiver.example
urlformat = https://%%host%%/receiver-private?token=receiver-only
`, filepath.Join(dir, "data"), probeName, probeName)
			if err := os.WriteFile(path, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
			receiver, err := LoadSmokePingConfig(dir, path)
			if err != nil {
				t.Fatal(err)
			}
			settings := receiver.SmokeSenderConfigs[smokeSourceID("site")]
			wire, err := json.Marshal(settings)
			if err != nil || settings == nil || strings.Contains(string(wire), "receiver-private") || strings.Contains(string(wire), "receiver-only") {
				t.Fatalf("receiver exposed URL settings: %s (%v)", wire, err)
			}
			local := filepath.Join(dir, "sender")
			text = fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 60
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ %s
binary = /bin/false
*** Slaves ***
secrets = secrets
+ agent1
display_name = Agent
color = 112233
++ override
Probes.%s.binary = %s
*** Targets ***
probe = %s
+ site
host = sender.example
urlformat = https://%%host%%/local-private?token=sender-only
agent = local-agent
timeout = 2
insecure_ssl = 1
follow_redirects = yes
include_redirects = yes
fail_on_http_error = yes
%s`, filepath.Join(dir, "data"), probeName, probeName, binary, probeName, transfer)
			if err := os.WriteFile(local, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
			assignments := []smokeping.SenderAssignment{{Path: "site", Pings: 3, Config: settings}}
			cfg, err := LoadSmokePingSenderBootstrap(dir, local, "agent1", assignments)
			if err != nil {
				t.Fatal(err)
			}
			if len(cfg.SmokeCurlProbes) != 1 {
				t.Fatalf("Curl probes: %+v", cfg.SmokeCurlProbes)
			}
			probe := cfg.SmokeCurlProbes[0]
			if probe.Host != "receiver.example" || probe.Command != binary || probe.Count != 3 || probe.Interval != 30*time.Second ||
				probe.Options.URLFormat != "https://%host%/local-private?token=sender-only" || probe.Options.Timeout != 2 ||
				probe.Options.Agent != "local-agent" || !probe.Options.Insecure || !probe.Options.Follow ||
				!probe.Options.IncludeRedirects || !probe.Options.FailOnHTTPError {
				t.Fatalf("Curl bootstrap merged wrong settings: %+v", probe)
			}
			msg, err := probe.Once(context.Background())
			want := 5.0
			if probeName == "AnotherCurl" {
				want = 1
			}
			if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != want {
				t.Fatalf("Curl measurement: %+v (%v)", msg, err)
			}
			for _, change := range []func(*smokeping.SenderAssignment){
				func(a *smokeping.SenderAssignment) { a.Path = "unconfigured" },
				func(a *smokeping.SenderAssignment) {
					a.Config.Probe = "AnotherCurl"
					if probeName == "AnotherCurl" {
						a.Config.Probe = "Curl"
					}
				},
				func(a *smokeping.SenderAssignment) { a.Config.Host = "localhost\nurlformat = file:///etc/passwd" },
				func(a *smokeping.SenderAssignment) { a.Config.DNSLookup = "example.com" },
				func(a *smokeping.SenderAssignment) { a.Config.Interface = "receiver-interface" },
				func(a *smokeping.SenderAssignment) { a.Pings = 0 },
			} {
				assignment := assignments[0]
				copy := *settings
				assignment.Config = &copy
				change(&assignment)
				if _, err := LoadSmokePingSenderBootstrap(dir, local, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
					t.Errorf("accepted invalid Curl assignment: %+v", assignment)
				}
			}
		})
	}
}
