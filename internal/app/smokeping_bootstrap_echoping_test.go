package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingEchoPingBootstrapRealProbes(t *testing.T) {
	binary := os.Getenv("REAL_ECHOPING")
	if binary == "" {
		t.Skip("set REAL_ECHOPING to an echoping executable")
	}
	for _, name := range []string{"EchoPingHttp", "EchoPingHttps", "EchoPingPlugin"} {
		t.Run(name, func(t *testing.T) {
			host := "127.0.0.1"
			var options string
			var requests chan string
			if name == "EchoPingPlugin" {
				plugin := os.Getenv("REAL_ECHOPING_RANDOM")
				if plugin == "" {
					t.Skip("set REAL_ECHOPING_RANDOM to the random plugin")
				}
				options = "plugin = " + plugin + "\n"
			} else {
				requests = make(chan string, 8)
				server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests <- r.URL.String()
					_, _ = fmt.Fprintln(w, "ready")
				}))
				if name == "EchoPingHttps" {
					server.StartTLS()
				} else {
					server.Start()
				}
				defer server.Close()
				var port string
				var err error
				host, port, err = net.SplitHostPort(server.Listener.Addr().String())
				if err != nil {
					t.Fatal(err)
				}
				options = "url = /sender-path?token=sender-only\nport = " + port + "\n"
			}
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
timeout = 2
waittime = 0.01
%s`, filepath.Join(dir, "data"), name, binary, name, options)
			if err := os.WriteFile(path, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
			assignments := []smokeping.SenderAssignment{{Path: "site", Pings: 2, Config: &smokeping.SenderProbeConfig{
				Host: host, Probe: name, Step: 30,
			}}}
			cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			msg, err := cfg.SmokeEchoPingProbes[0].Once(ctx)
			if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
				t.Fatalf("real EchoPing bootstrap: %+v (%v)", msg, err)
			}
			if requests != nil {
				for range 2 {
					select {
					case request := <-requests:
						if request != "/sender-path?token=sender-only" {
							t.Errorf("wrong local request: %s", request)
						}
					case <-ctx.Done():
						t.Fatal("missing local HTTP request")
					}
				}
			}
		})
	}
}

func TestSmokePingEchoPingBootstrapKeepsLocalSettings(t *testing.T) {
	for _, tc := range []struct {
		probe, receiver, local, request string
	}{
		{"EchoPingHttp", "url = /receiver-private?token=receiver-only\n", "url = /sender-private?token=sender-only\nignore_cache = yes\nrevalidate_data = yes\naccept_redirects = yes\n", "/sender-private?token=sender-only"},
		{"EchoPingHttps", "url = /receiver-private?token=receiver-only\n", "url = /sender-private?token=sender-only\n", "/sender-private?token=sender-only"},
		{"EchoPingIcp", "url = http://receiver.example/receiver-only\n", "url = http://sender.example/sender-only\n", "http://sender.example/sender-only"},
		{"EchoPingPlugin", "plugin = receiver-only\n", "plugin = sender-only\n", "sender-only"},
		{"EchoPingDNS", "dns_request = receiver-only.example\n", "dns_request = sender-only.example\ndns_type = AAAA\ndns_tcp = yes\n", "sender-only.example"},
		{"EchoPingLDAP", "ldap_request = receiver-only\n", "ldap_request = sender-only\nldap_base = dc=sender-only\nldap_scope = sub\n", "sender-only"},
		{"EchoPingWhois", "whois_request = receiver-only.example\n", "whois_request = sender-only.example\n", "sender-only.example"},
	} {
		t.Run(tc.probe, func(t *testing.T) {
			dir := t.TempDir()
			binary, argsPath := filepath.Join(dir, "echoping"), filepath.Join(dir, "args")
			script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$@\" > %q\ncount=0\nwhile [ \"$#\" -gt 0 ]; do\ncase \"$1\" in -n) count=\"$2\"; shift;; esac\nshift\ndone\nwhile [ \"$count\" -gt 0 ]; do\nprintf 'Elapsed time: 0.005 seconds\\n'\ncount=$((count - 1))\ndone\n", argsPath)
			if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			config := func(host, command, options string, step, pings int) string {
				return fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = %d
pings = %d
AVERAGE 0.5 1 100
*** Probes ***
+ %s
binary = %s
*** Targets ***
probe = %s
+ site
host = %s
%s`, filepath.Join(dir, "data"), step, pings, tc.probe, command, tc.probe, host, options)
			}
			path := filepath.Join(dir, "receiver")
			if err := os.WriteFile(path, []byte(config("receiver.example", "/bin/true", tc.receiver, 30, 2)), 0600); err != nil {
				t.Fatal(err)
			}
			receiver, err := LoadSmokePingConfig(dir, path)
			if err != nil {
				t.Fatal(err)
			}
			settings := receiver.SmokeSenderConfigs[smokeSourceID("site")]
			wire, err := json.Marshal(settings)
			if err != nil || settings == nil || settings.EchoPing != nil || strings.Contains(string(wire), "receiver-only") || strings.Contains(string(wire), "receiver-private") {
				t.Fatalf("advertised private EchoPing settings: %s (%v)", wire, err)
			}
			path = filepath.Join(dir, "sender")
			localOptions := "timeout = 2\nwaittime = 0.01\npriority = 2\ntos = 0xa0\nipversion = 4\n" + tc.local
			wantHost := "receiver.example"
			if tc.probe == "EchoPingHttp" || tc.probe == "EchoPingHttps" {
				localOptions += "port = 1234\n"
				wantHost += ":1234"
			}
			text := config("sender.example", "/bin/false", localOptions, 60, 1)
			override := fmt.Sprintf("*** Slaves ***\nsecrets = secrets\n+ agent1\ndisplay_name = Agent\ncolor = 112233\n++ override\nProbes.%s.binary = %s\n", tc.probe, binary)
			text = strings.Replace(text, "*** Targets ***", override+"*** Targets ***", 1)
			if err := os.WriteFile(path, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
			local, err := smokeping.ParseFile(path)
			if err != nil {
				t.Fatal(err)
			}
			assignments := []smokeping.SenderAssignment{{Path: "site", Pings: 2, Config: settings}}
			cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
			if err != nil {
				t.Fatal(err)
			}
			if len(cfg.SmokeEchoPingProbes) != 1 {
				t.Fatalf("EchoPing probes: %+v", cfg.SmokeEchoPingProbes)
			}
			probe := cfg.SmokeEchoPingProbes[0]
			if probe.Host != "receiver.example" || probe.Command != binary || probe.Count != 2 || probe.Interval != 30*time.Second || probe.Options != local.Targets[0].EchoPing {
				t.Fatalf("incorrect sender-local EchoPing merge: %+v", probe)
			}
			if err := PreflightProbes(context.Background(), cfg); err != nil {
				t.Fatal(err)
			}
			msg, err := probe.Once(context.Background())
			if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != float64(5) {
				t.Fatalf("EchoPing measurement: %+v (%v)", msg, err)
			}
			args, err := os.ReadFile(argsPath)
			if err != nil || !strings.Contains(string(args), tc.request) || !strings.Contains(string(args), wantHost) || strings.Contains(string(args), "receiver-only") {
				t.Fatalf("EchoPing did not execute local settings: %s (%v)", args, err)
			}
			for _, change := range []func(*smokeping.SenderAssignment){
				func(a *smokeping.SenderAssignment) { a.Path = "unconfigured" },
				func(a *smokeping.SenderAssignment) {
					a.Config.Probe = "EchoPingPlugin"
					if tc.probe == "EchoPingPlugin" {
						a.Config.Probe = "EchoPingHttp"
					}
				},
				func(a *smokeping.SenderAssignment) { a.Config.Host = "localhost\nplugin = receiver-only" },
				func(a *smokeping.SenderAssignment) { a.Config.DNSLookup = "receiver-only.example" },
				func(a *smokeping.SenderAssignment) { a.Config.Interface = "receiver-interface" },
				func(a *smokeping.SenderAssignment) { a.Config.EchoPing = &smokeping.SenderEchoPingConfig{Timeout: "1"} },
				func(a *smokeping.SenderAssignment) { a.Pings = 0 },
			} {
				assignment := assignments[0]
				copy := *settings
				assignment.Config = &copy
				change(&assignment)
				if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
					t.Errorf("accepted invalid EchoPing assignment: %+v", assignment)
				}
			}
		})
	}
}

func TestSmokePingEchoPingBootstrapRejectsInvalidLocalSettings(t *testing.T) {
	assignment := smokeping.SenderAssignment{Path: "site", Pings: 1, Config: &smokeping.SenderProbeConfig{
		Host: "localhost", Probe: "EchoPingHttp", Step: 30,
	}}
	for _, change := range []func(*smokeping.EchoPingOptions){
		func(o *smokeping.EchoPingOptions) { o.URL = "/sender-secret\nplugin = other" },
		func(o *smokeping.EchoPingOptions) { o.URL = "/sender-secret#fragment" },
		func(o *smokeping.EchoPingOptions) { o.URL = "/sender-secret\\" },
		func(o *smokeping.EchoPingOptions) { o.URL = "/sender-secret" + strings.Repeat("x", 1024) },
		func(o *smokeping.EchoPingOptions) { o.Mode = "EchoPingHttps" },
		func(o *smokeping.EchoPingOptions) { o.Timeout = "NaN" },
		func(o *smokeping.EchoPingOptions) { o.Port = "65536" },
		func(o *smokeping.EchoPingOptions) { o.Plugin = "sender-secret" },
		func(o *smokeping.EchoPingOptions) { o.DNSTCP = true },
	} {
		target := smokeping.Target{EchoPing: smokeping.EchoPingOptions{Mode: "EchoPingHttp", Timeout: "10", URL: "/"}}
		change(&target.EchoPing)
		_, err := parseBootstrapTarget(assignment, &smokeping.ProbeConfig{}, &target)
		if err == nil {
			t.Errorf("accepted invalid local options: %+v", target.EchoPing)
		} else if strings.Contains(err.Error(), "sender-secret") {
			t.Errorf("exposed local settings: %v", err)
		}
	}
}

func TestSmokePingEchoPingBootstrap(t *testing.T) {
	for _, tc := range []struct {
		probe, options string
	}{
		{"EchoPing", "udp = yes\nsize = 64\nfill = x\n"},
		{"EchoPingChargen", "size = 64\nfill = x\n"},
		{"EchoPingDiscard", "size = 64\nfill = x\n"},
		{"EchoPingSmtp", ""},
	} {
		t.Run(tc.probe, func(t *testing.T) {
			dir := t.TempDir()
			binary := filepath.Join(dir, "echoping")
			script := "#!/bin/sh\nprintf 'Elapsed time: 0.005 seconds\\nElapsed time: 0.005 seconds\\nElapsed time: 0.005 seconds\\n'\n"
			if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "config")
			text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ %s
binary = %s
*** Targets ***
probe = %s
slaves = agent1
timeout = 2
waittime = 0.25
priority = 2
tos = 0xa0
ipversion = 4
%s
+ first
host = localhost
+ second
host = localhost
pings = 4
`, filepath.Join(dir, "data"), tc.probe, binary, tc.probe, tc.options)
			if err := os.WriteFile(path, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
			receiver, err := LoadSmokePingConfig(dir, path)
			if err != nil {
				t.Fatal(err)
			}
			assignments := []smokeping.SenderAssignment{
				{Path: "first", Pings: 3, Config: receiver.SmokeSenderConfigs[smokeSourceID("first")]},
				{Path: "second", Pings: 4, Config: receiver.SmokeSenderConfigs[smokeSourceID("second")]},
			}
			selected, err := LoadSmokePingSenderAssignments(dir, path, "agent1", assignments)
			if err != nil || len(selected.SmokeEchoPingProbes) != 2 {
				t.Fatalf("EchoPing assignment selection: %+v (%v)", selected.SmokeEchoPingProbes, err)
			}
			cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
			if err != nil {
				t.Fatal(err)
			}
			if len(cfg.SmokeEchoPingProbes) != 2 || cfg.SmokeEchoPingProbes[0].Command != binary ||
				cfg.SmokeEchoPingProbes[0].Options.Mode != tc.probe || cfg.SmokeEchoPingProbes[0].Options.WaitTime != "0.25" ||
				cfg.SmokeEchoPingProbes[1].Count != 4 {
				t.Fatalf("unexpected EchoPing bootstrap: %+v", cfg.SmokeEchoPingProbes)
			}
			msg, err := cfg.SmokeEchoPingProbes[0].Once(context.Background())
			if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] != float64(5) {
				t.Fatalf("EchoPing result: %+v (%v)", msg, err)
			}
			for _, change := range []func(*smokeping.SenderEchoPingConfig){
				func(c *smokeping.SenderEchoPingConfig) { c.Timeout = "2\nbinary = /bin/sh" },
				func(c *smokeping.SenderEchoPingConfig) { c.Timeout = "" },
				func(c *smokeping.SenderEchoPingConfig) { c.Priority = "256" },
				func(c *smokeping.SenderEchoPingConfig) { c.IPVersion = "7" },
			} {
				assignment := assignments[0]
				settings := *assignment.Config
				options := *settings.EchoPing
				settings.EchoPing = &options
				assignment.Config = &settings
				change(&options)
				if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
					t.Errorf("accepted invalid EchoPing settings %+v", options)
				}
			}
			if tc.probe != "EchoPing" {
				assignment := assignments[0]
				settings := *assignment.Config
				options := *settings.EchoPing
				options.UDP = true
				settings.EchoPing, assignment.Config = &options, &settings
				if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
					t.Error("accepted unsupported UDP")
				}
			}
		})
	}
}

func TestSmokePingEchoPingBootstrapMissingAssignments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ EchoPingHttp
binary = /bin/true
+ EchoPingPlugin
binary = /bin/true
*** Targets ***
+ http
probe = EchoPingHttp
host = localhost
url = /private?token=example
+ plugin
probe = EchoPingPlugin
host = localhost
plugin = example
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"http", "plugin"} {
		settings := cfg.SmokeSenderConfigs[smokeSourceID(target)]
		if settings == nil || settings.EchoPing != nil {
			t.Errorf("missing common or advertised private %s settings", target)
		}
		assignments := []smokeping.SenderAssignment{{Path: target, Pings: 3}}
		selected, err := LoadSmokePingSenderAssignments(dir, path, "agent1", assignments)
		if err != nil || len(selected.SmokeEchoPingProbes) != 1 {
			t.Errorf("local %s assignment failed: %v", target, err)
		}
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments); err == nil {
			t.Errorf("accepted missing %s automatic configuration", target)
		}
		otherProbe := "EchoPingPlugin"
		if target == "plugin" {
			otherProbe = "EchoPingHttp"
		}
		assignments[0].Config = &smokeping.SenderProbeConfig{Probe: otherProbe, Host: "localhost", Step: 30}
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments); err == nil {
			t.Errorf("accepted %s assignment for a different locally declared probe", target)
		}
	}
}
