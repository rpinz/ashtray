package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/incidenttrace"
	"github.com/rpinz/ashtray/internal/smokeping"
)

type incidentTestResolver struct{ calls atomic.Int32 }

func (r *incidentTestResolver) LookupNetIP(_ context.Context, _, _ string) ([]netip.Addr, error) {
	r.calls.Add(1)
	return []netip.Addr{netip.MustParseAddr("192.0.2.10")}, nil
}

func incidentTestConfig(hosts map[string]string) Config {
	cfg := Config{SmokeTargets: map[string]smokeping.SlaveTarget{}, SmokeSenderConfigs: map[string]*smokeping.SenderProbeConfig{}}
	for path, host := range hosts {
		id := smokeSourceID(path)
		cfg.SmokeTargets[id] = smokeping.SlaveTarget{Path: path, Host: host}
		cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{Host: host, Probe: "FPing"}
		cfg.Probes = append(cfg.Probes, fping.Probe{Name: id, Hosts: []string{host}, SmokeMode: true})
	}
	return cfg
}

func incidentTestJSON(executable string, targets ...string) map[string]any {
	return map[string]any{
		"executable": executable, "vantage": "edge1", "targets": targets,
		"timeout": "5s", "dns_timeout": "1s", "cooldown": "1m",
		"concurrent": 1, "history": 4, "hops": 5,
	}
}

func incidentTestWrite(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "incident.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func incidentTestMarshal(t *testing.T, value any) []byte {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestIncidentTraceLoaderNoTrafficUntilCapture(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "calls")
	exe := filepath.Join(dir, "trace")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + marker + "'\nprintf '1 192.0.2.1 1 ms\\n'\n"
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := incidentTestConfig(map[string]string{"group/name": "example.test", "group/v4": "192.0.2.2", "group/v6": "2001:db8::1"})
	cfg.SmokeSenderConfigs[smokeSourceID("group/v6")].Probe = "FPing6"
	cfg.SmokeSlave = &smokeping.SlaveConfig{SlaveName: "edge1"}
	data := incidentTestMarshal(t, incidentTestJSON(exe, "group/name", "group/v4", "group/v6"))
	settings, err := LoadIncidentTraceConfig(incidentTestWrite(t, data), cfg, "edge1")
	if err != nil {
		t.Fatal(err)
	}
	if settings.Vantage != "edge1" || len(settings.Trace.Targets) != 3 {
		t.Fatalf("settings: %+v", settings)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("load executed trace: %v", err)
	}
	resolver := &incidentTestResolver{}
	settings.Trace.Resolver = resolver
	manager, err := incidenttrace.New(settings.Trace)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	if resolver.calls.Load() != 0 {
		t.Fatal("lookup before capture")
	}
	for _, path := range []string{"group/name", "group/v4", "group/v6"} {
		ch, err := manager.Capture(context.Background(), path, incidenttrace.Incident)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case result := <-ch:
			if result.Error != "" {
				t.Fatalf("capture: %+v", result)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("capture timed out")
		}
	}
	args, err := os.ReadFile(marker)
	if err != nil || resolver.calls.Load() != 1 || !strings.Contains(string(args), "-4") || !strings.Contains(string(args), "-6") {
		t.Fatalf("trace arguments %q, lookups %d, error %v", args, resolver.calls.Load(), err)
	}
}

func TestIncidentTraceLoaderRejectsUnsafeJSON(t *testing.T) {
	cfg := incidentTestConfig(map[string]string{"group/name": "example.test"})
	base := incidentTestJSON("/bin/true", "group/name")
	tests := map[string]func(map[string]any){
		"unknown field":    func(m map[string]any) { m["password"] = "secret" },
		"missing field":    func(m map[string]any) { delete(m, "cooldown") },
		"null value":       func(m map[string]any) { m["history"] = nil },
		"relative binary":  func(m map[string]any) { m["executable"] = "traceroute" },
		"bad binary":       func(m map[string]any) { m["executable"] = "/no/such/traceroute" },
		"wrong vantage":    func(m map[string]any) { m["vantage"] = "other" },
		"unknown target":   func(m map[string]any) { m["targets"] = []string{"missing"} },
		"duplicate target": func(m map[string]any) { m["targets"] = []string{"group/name", "group/name"} },
		"unsafe path":      func(m map[string]any) { m["targets"] = []string{"../name"} },
		"short cooldown":   func(m map[string]any) { m["cooldown"] = "59s" },
		"long timeout":     func(m map[string]any) { m["timeout"] = "31s" },
		"long dns":         func(m map[string]any) { m["dns_timeout"] = "6s" },
		"many processes":   func(m map[string]any) { m["concurrent"] = 3 },
		"large history":    func(m map[string]any) { m["history"] = 129 },
		"many hops":        func(m map[string]any) { m["hops"] = 31 },
		"bad duration":     func(m map[string]any) { m["timeout"] = "nan" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			m := make(map[string]any, len(base))
			for key, value := range base {
				m[key] = value
			}
			mutate(m)
			if _, err := LoadIncidentTraceConfig(incidentTestWrite(t, incidentTestMarshal(t, m)), cfg, "edge1"); err == nil {
				t.Fatal("unsafe config accepted")
			}
		})
	}
	data := incidentTestMarshal(t, base)
	for _, invalid := range [][]byte{
		append(append([]byte(nil), data...), []byte(` {}`)...),
		append(append([]byte(nil), data[:len(data)-1]...), []byte(`,"vantage":"edge1"}`)...),
		append(append([]byte(nil), data[:len(data)-1]...), []byte(`,"Vantage":"edge1"}`)...),
		make([]byte, incidentTraceConfigLimit+1),
	} {
		if _, err := LoadIncidentTraceConfig(incidentTestWrite(t, invalid), cfg, "edge1"); err == nil {
			t.Fatal("malformed or oversized config accepted")
		}
	}
	if _, err := LoadIncidentTraceConfig("relative.json", cfg, "edge1"); err == nil {
		t.Fatal("relative config path accepted")
	}
}

func TestIncidentTraceLoaderRejectsIneligibleTargets(t *testing.T) {
	tests := map[string]func(*Config){
		"dynamic":      func(c *Config) { c.SmokeDynamicTargets = map[string]string{"group/name": "not-used"} },
		"remote probe": func(c *Config) { c.SmokeSenderConfigs[smokeSourceID("group/name")].Probe = "RemoteFPing" },
		"unmonitored":  func(c *Config) { c.Probes = nil },
		"non native":   func(c *Config) { c.Probes[0].SmokeMode = false },
		"source":       func(c *Config) { c.Probes[0].SmokeOptions.SourceAddress = "192.0.2.1" },
		"interface":    func(c *Config) { c.Probes[0].SmokeOptions.Interface = "eth0" },
		"ambiguous":    func(c *Config) { c.Probes = append(c.Probes, c.Probes[0]) },
		"credential destination": func(c *Config) {
			host := "https://user:pass@example.test"
			id := smokeSourceID("group/name")
			c.SmokeTargets[id] = smokeping.SlaveTarget{Path: "group/name", Host: host}
			c.SmokeSenderConfigs[id].Host = host
			c.Probes[0].Hosts[0] = host
		},
		"sender mismatch": func(c *Config) { c.SmokeSlave = &smokeping.SlaveConfig{SlaveName: "other"} },
	}

	path := incidentTestWrite(t, incidentTestMarshal(t, incidentTestJSON("/bin/true", "group/name")))
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := incidentTestConfig(map[string]string{"group/name": "example.test"})
			mutate(&cfg)
			if _, err := LoadIncidentTraceConfig(path, cfg, "edge1"); err == nil {
				t.Fatal("ineligible target accepted")
			}
		})
	}
}

func TestIncidentTraceLoaderWithNativeConfig(t *testing.T) {
	dir := t.TempDir()
	native := `*** General ***
datadir = DATA_DIR
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ FPing
binary = /bin/true
*** Targets ***
probe = FPing
+ group
++ router
host = example.test
`
	nativePath := filepath.Join(dir, "native.conf")
	if err := os.WriteFile(nativePath, []byte(strings.ReplaceAll(native, "DATA_DIR", dir)), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, nativePath)
	if err != nil {
		t.Fatal(err)
	}
	path := incidentTestWrite(t, incidentTestMarshal(t, incidentTestJSON("/bin/true", "group/router")))
	settings, err := LoadIncidentTraceConfig(path, cfg, "edge1")
	if err != nil || settings.Trace.Targets["group/router"] != "example.test" {
		t.Fatalf("native target: %+v, %v", settings, err)
	}
}
