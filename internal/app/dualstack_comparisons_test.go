package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rpinz/ashtray/internal/web"
)

const dualStackFixtureJSON = `{"pairs":[{"name":"edge","ipv4":{"target":"Network/v4","sender":"local"},"ipv6":{"target":"Network/v6","sender":"agent6"}}]}`

func dualStackAppFixture(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "smokeping.conf")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Slaves ***
secrets = secrets
+ agent6
display_name = Friendly IPv6 label
color = 112233
*** Probes ***
+ FPing
binary = /not-executed/fping
protocol = 4
+ FPing6
binary = /not-executed/fping
*** Targets ***
probe = FPing
+ Network
++ v4
host = 192.0.2.1
++ v6
probe = FPing6
host = 2001:db8::1
slaves = agent6
nomasterpoll = yes
hide = yes
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func loadDualStackJSON(t *testing.T, data string, cfg Config) ([]web.SmokeDualStackComparison, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dualstack.json")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return LoadSmokeDualStackComparisons(path, cfg)
}

func TestLoadSmokeDualStackComparisonsNativeMetadata(t *testing.T) {
	cfg := dualStackAppFixture(t)
	before, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	comparisons, err := loadDualStackJSON(t, dualStackFixtureJSON, cfg)
	if err != nil || len(comparisons) != 1 {
		t.Fatalf("load native pair: %#v %v", comparisons, err)
	}
	got := comparisons[0]
	if got.Label != "edge" || got.Group != "targets" ||
		got.IPv4.Source != smokeSourceID("Network/v4") || got.IPv4.Host != "192.0.2.1" ||
		got.IPv4.Address != got.IPv4.Host || got.IPv4.Sender != web.SmokeDualStackLocalSender ||
		got.IPv6.Source != smokeSourceID("Network/v6")+"~agent6" || got.IPv6.Host != "2001:db8::1" ||
		got.IPv6.Address != got.IPv6.Host || got.IPv6.Sender != "agent6" {
		t.Fatalf("archive or actual sender identity changed: %#v", got)
	}
	after, err := json.Marshal(cfg)
	if err != nil || string(before) != string(after) {
		t.Fatalf("loader mutated native configuration: %v", err)
	}

	dashboard, err := web.NewDashboard(2)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.ConfigureTargetTree(cfg.TargetTree)
	dashboard.ConfigureSmokeHistoryHosts(map[string]string{got.IPv4.Source: got.IPv4.Host})
	dashboard.ConfigureRemoteSmokeTargets([]web.RemoteSmokeTarget{{
		Source: got.IPv6.Source, LocalSource: smokeSourceID("Network/v6"),
		Host: got.IPv6.Host, Sender: "Friendly IPv6 label", SenderIdentity: "agent6", History: true,
	}})
	dashboard.ConfigureSmokeHistory(map[string]bool{got.IPv4.Source: true, got.IPv6.Source: true},
		func(context.Context, string, string, string, int64, map[string]any) (web.SmokeHistorySeries, error) {
			return web.SmokeHistorySeries{}, nil
		})
	if err := dashboard.ConfigureSmokeDualStackComparisons(comparisons); err != nil {
		t.Fatalf("adapter result rejected by dashboard: %v", err)
	}
	response := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "Compare IPv4 / IPv6 history") {
		t.Fatalf("hidden remote member leaked in navigation: %d %s", response.Code, response.Body)
	}
	response = httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/smoke-dualstack?source="+got.Source+"&group=targets", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Sender: agent6") ||
		strings.Contains(response.Body.String(), "Sender: Friendly IPv6 label") {
		t.Fatalf("remote sender identity was replaced by display label: %d %s", response.Code, response.Body)
	}
}

func TestLoadSmokeDualStackComparisonsRejectsInputErrors(t *testing.T) {
	cfg := dualStackAppFixture(t)
	for name, data := range map[string]string{
		"empty":                   "",
		"truncated":               `{"pairs":[`,
		"null":                    `null`,
		"empty pairs":             `{"pairs":[]}`,
		"null pairs":              `{"pairs":null}`,
		"array instead of object": `[]`,
		"trailing value":          dualStackFixtureJSON + `{}`,
		"unknown field":           strings.Replace(dualStackFixtureJSON, `"name":"edge"`, `"name":"edge","auto":true`, 1),
		"missing sender":          strings.Replace(dualStackFixtureJSON, `"sender":"local"`, `"sender":""`, 1),
		"unknown target":          strings.Replace(dualStackFixtureJSON, "Network/v4", "Network/missing", 1),
		"unknown sender":          strings.Replace(dualStackFixtureJSON, "agent6", "missing", 1),
		"duplicate object key":    strings.Replace(dualStackFixtureJSON, `"name":"edge"`, `"name":"edge","name":"other"`, 1),
		"duplicate case alias":    strings.Replace(dualStackFixtureJSON, `"name":"edge"`, `"name":"edge","Name":"other"`, 1),
		"duplicate escaped key":   strings.Replace(dualStackFixtureJSON, `"name":"edge"`, `"name":"edge","\u006eame":"other"`, 1),
		"traversal":               strings.Replace(dualStackFixtureJSON, "Network/v4", "Network/../v4", 1),
		"absolute target":         strings.Replace(dualStackFixtureJSON, "Network/v4", "/Network/v4", 1),
		"empty component":         strings.Replace(dualStackFixtureJSON, "Network/v4", "Network//v4", 1),
		"encoded traversal":       strings.Replace(dualStackFixtureJSON, "Network/v4", "Network/%2e%2e/v4", 1),
		"backslash path":          strings.Replace(dualStackFixtureJSON, "Network/v4", `Network\\v4`, 1),
		"unsafe pair name":        strings.Replace(dualStackFixtureJSON, `"name":"edge"`, `"name":"../edge"`, 1),
		"long pair name":          strings.Replace(dualStackFixtureJSON, `"name":"edge"`, `"name":"`+strings.Repeat("x", 129)+`"`, 1),
		"null member":             `{"pairs":[{"name":"edge","ipv4":null,"ipv6":{"target":"Network/v6","sender":"agent6"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := loadDualStackJSON(t, data, cfg); err == nil || got != nil {
				t.Fatalf("invalid input accepted: %#v %v", got, err)
			}
		})
	}
	var document dualStackFile
	if err := json.Unmarshal([]byte(dualStackFixtureJSON), &document); err != nil {
		t.Fatal(err)
	}
	first := document.Pairs[0]
	for _, duplicateName := range []bool{true, false} {
		second := first
		if !duplicateName {
			second.Name = "other"
		}
		document.Pairs = []dualStackPair{first, second}
		data, _ := json.Marshal(document)
		if got, err := loadDualStackJSON(t, string(data), cfg); err == nil || got != nil {
			t.Fatalf("duplicate pair accepted: %#v %v", got, err)
		}
	}
	document.Pairs = make([]dualStackPair, dualStackPairLimit+1)
	for i := range document.Pairs {
		document.Pairs[i] = first
		document.Pairs[i].Name = fmt.Sprintf("pair%d", i)
	}
	data, _ := json.Marshal(document)
	if _, err := loadDualStackJSON(t, string(data), cfg); err == nil || !strings.Contains(err.Error(), "1 to 64") {
		t.Fatalf("pair bound not enforced: %v", err)
	}
}

func TestLoadSmokeDualStackComparisonsRejectsConfigErrors(t *testing.T) {
	for name, mutate := range map[string]func(*Config){
		"missing archive": func(cfg *Config) { delete(cfg.SmokeRRD, "rrd_"+smokeSourceID("Network/v4")) },
		"archive ping mismatch": func(cfg *Config) {
			key := "rrd_" + smokeSourceID("Network/v4")
			store := cfg.SmokeRRD[key]
			store.Pings++
			cfg.SmokeRRD[key] = store
		},
		"no average history": func(cfg *Config) {
			key := "rrd_" + smokeSourceID("Network/v4")
			store := cfg.SmokeRRD[key]
			store.Archives = []string{"RRA:MAX:0.5:1:100"}
			cfg.SmokeRRD[key] = store
		},
		"dynamic archive": func(cfg *Config) {
			key := "rrd_" + smokeSourceID("Network/v4")
			store := cfg.SmokeRRD[key]
			store.DynamicAddressFile = "v4.adr"
			cfg.SmokeRRD[key] = store
		},
		"dynamic target":        func(cfg *Config) { cfg.SmokeDynamicTargets["Network/v4"] = "secret-hash" },
		"missing sender config": func(cfg *Config) { delete(cfg.SmokeSenderConfigs, smokeSourceID("Network/v4")) },
		"hostname": func(cfg *Config) {
			source := smokeSourceID("Network/v4")
			target := cfg.SmokeTargets[source]
			target.Host = "not-resolved.example"
			cfg.SmokeTargets[source] = target
		},
		"wrong IPv6 family": func(cfg *Config) {
			source := smokeSourceID("Network/v6")
			target := cfg.SmokeTargets[source]
			target.Host = "192.0.2.6"
			cfg.SmokeTargets[source] = target
		},
		"mapped IPv4": func(cfg *Config) {
			source := smokeSourceID("Network/v6")
			target := cfg.SmokeTargets[source]
			target.Host = "::ffff:192.0.2.6"
			cfg.SmokeTargets[source] = target
		},
		"conflicting family option":     func(cfg *Config) { cfg.SmokeSenderConfigs[smokeSourceID("Network/v4")].Protocol = "6" },
		"unassigned sender":             func(cfg *Config) { cfg.SmokeTargetSlaves[smokeSourceID("Network/v6")] = nil },
		"missing native sender":         func(cfg *Config) { delete(cfg.SmokeNativeSlaves, "agent6") },
		"missing local probe":           func(cfg *Config) { cfg.Probes = nil },
		"unbound local archive":         func(cfg *Config) { delete(cfg.ProbeOutputs, smokeSourceID("Network/v4")) },
		"different measured local host": func(cfg *Config) { cfg.Probes[0].Hosts = []string{"192.0.2.99"} },
		"stale sender address":          func(cfg *Config) { cfg.SmokeSenderConfigs[smokeSourceID("Network/v6")].Host = "2001:db8::99" },
		"unsupported measurement":       func(cfg *Config) { cfg.SmokeSenderConfigs[smokeSourceID("Network/v6")].Probe = "RemoteFPing" },
		"duplicate native path":         func(cfg *Config) { cfg.SmokeTargets["another-source"] = cfg.SmokeTargets[smokeSourceID("Network/v4")] },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := dualStackAppFixture(t)
			mutate(&cfg)
			if got, err := loadDualStackJSON(t, dualStackFixtureJSON, cfg); err == nil || got != nil {
				t.Fatalf("invalid configuration accepted: %#v %v", got, err)
			}
		})
	}
	cfg := dualStackAppFixture(t)
	localOnly := strings.Replace(dualStackFixtureJSON, `"sender":"agent6"`, `"sender":"local"`, 1)
	if got, err := loadDualStackJSON(t, localOnly, cfg); err == nil || got != nil {
		t.Fatalf("remote-only archive accepted as local measurement: %#v %v", got, err)
	}
}

func TestLoadSmokeDualStackComparisonsAddressChanges(t *testing.T) {
	cfg := dualStackAppFixture(t)
	before, err := loadDualStackJSON(t, dualStackFixtureJSON, cfg)
	if err != nil {
		t.Fatal(err)
	}
	source := smokeSourceID("Network/v6")
	target := cfg.SmokeTargets[source]
	target.Host = "2001:db8::2"
	cfg.SmokeTargets[source] = target
	if _, err := loadDualStackJSON(t, dualStackFixtureJSON, cfg); err == nil {
		t.Fatal("address changed without matching assignment metadata")
	}
	cfg.SmokeSenderConfigs[source].Host = target.Host
	archive := cfg.SmokeRRD["rrd_"+source]
	after, err := loadDualStackJSON(t, dualStackFixtureJSON, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if after[0].IPv6.Host != target.Host || after[0].IPv6.Address != target.Host ||
		after[0].IPv6.Source != before[0].IPv6.Source || after[0].IPv6.Sender != "agent6" ||
		!reflect.DeepEqual(archive, cfg.SmokeRRD["rrd_"+source]) ||
		before[0].IPv6.Address != "2001:db8::1" {
		t.Fatalf("address change rewrote identities, archive or earlier snapshot: before=%#v after=%#v", before, after)
	}
	delete(cfg.SmokeNativeSlaves, "agent6")
	cfg.SmokeMaster = &SmokeMasterConfig{Senders: []SmokeMasterSender{{Name: "agent6", DisplayName: "Different label"}}}
	if got, err := loadDualStackJSON(t, dualStackFixtureJSON, cfg); err != nil || got[0].IPv6.Sender != "agent6" {
		t.Fatalf("configured receiver sender identity not preserved: %#v %v", got, err)
	}
	localSource := smokeSourceID("Network/v4")
	local := cfg.SmokeTargets[localSource]
	local.Host = "192.0.2.2"
	cfg.SmokeTargets[localSource] = local
	cfg.SmokeSenderConfigs[localSource].Host = local.Host
	if _, err := loadDualStackJSON(t, dualStackFixtureJSON, cfg); err == nil {
		t.Fatal("local address changed without updating actual measured probe")
	}
	cfg.Probes[0].Hosts = []string{local.Host}
	if got, err := loadDualStackJSON(t, dualStackFixtureJSON, cfg); err != nil || got[0].IPv4.Address != local.Host {
		t.Fatalf("consistent local address change not reflected: %#v %v", got, err)
	}
}

func TestLoadSmokeDualStackComparisonsOptInAndFileBounds(t *testing.T) {
	if got, err := LoadSmokeDualStackComparisons("", Config{}); err != nil || got != nil {
		t.Fatalf("empty filename did not opt out: %#v %v", got, err)
	}
	cfg := dualStackAppFixture(t)
	dir := t.TempDir()
	for _, filename := range []string{dir, filepath.Join(dir, "missing")} {
		if _, err := LoadSmokeDualStackComparisons(filename, cfg); err == nil {
			t.Fatalf("invalid file accepted: %s", filename)
		}
	}
	if _, err := loadDualStackJSON(t, dualStackFixtureJSON+strings.Repeat(" ", dualStackFileLimit), cfg); err == nil {
		t.Fatal("oversized input accepted")
	}
	if _, err := loadDualStackJSON(t, dualStackFixtureJSON+strings.Repeat(" ", dualStackFileLimit-len(dualStackFixtureJSON)), cfg); err != nil {
		t.Fatalf("exact byte limit rejected: %v", err)
	}
	path := filepath.Join(dir, "pairs.json")
	if err := os.WriteFile(path, []byte(dualStackFixtureJSON), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSmokeDualStackComparisons(link, cfg); err == nil {
		t.Fatal("symlink accepted")
	}
}
