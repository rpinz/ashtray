package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"time"

	"github.com/rpinz/ashtray/internal/incidenttrace"
)

const incidentTraceConfigLimit = 64 << 10

var incidentTraceIdentity = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var incidentTracePath = regexp.MustCompile(`^[A-Za-z0-9_-]+(?:/[A-Za-z0-9_-]+)*$`)

// IncidentTraceSettings is an operator-local opt-in, not sender-provided data.
// Vantage identifies the machine on which the captures actually execute.
type IncidentTraceSettings struct {
	Vantage string
	Trace   incidenttrace.Config
}

type incidentTraceJSON struct {
	Executable string   `json:"executable"`
	Vantage    string   `json:"vantage"`
	Targets    []string `json:"targets"`
	Timeout    string   `json:"timeout"`
	DNSTimeout string   `json:"dns_timeout"`
	Cooldown   string   `json:"cooldown"`
	Concurrent int      `json:"concurrent"`
	History    int      `json:"history"`
	Hops       int      `json:"hops"`
}

// LoadIncidentTraceConfig reads a bounded standalone JSON file without DNS,
// execution, or network activity. localVantage is the trusted identity of this
// process, not an identity received with a remote measurement. cfg must come
// from trusted local native configuration, not remote sender bootstrap data.
// Only locally running, static native FPing/FPing6 targets are eligible;
// RemoteFPing and targets whose source/interface routing cannot be reproduced
// are excluded. DNS answers and routing may differ from those of the probe.
//
// The file must contain all fields: executable (absolute path), vantage,
// targets (native paths), timeout, dns_timeout, cooldown (Go duration strings),
// concurrent, history, and hops. No credentials or extra fields are accepted.
// The returned config is independently owned and may be passed to
// incidenttrace.New. Loading does not enable any automatic capture.
func LoadIncidentTraceConfig(path string, cfg Config, localVantage string) (IncidentTraceSettings, error) {
	if !filepath.IsAbs(path) {
		return IncidentTraceSettings{}, errors.New("incident trace config path must be absolute")
	}
	file, err := openIncidentTraceConfig(path)
	if err != nil {
		return IncidentTraceSettings{}, fmt.Errorf("open incident trace config: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return IncidentTraceSettings{}, errors.New("incident trace config must be a regular file")
	}
	if err := validateIncidentTraceConfigFile(file); err != nil {
		return IncidentTraceSettings{}, err
	}
	data, err := io.ReadAll(io.LimitReader(file, incidentTraceConfigLimit+1))
	if err != nil || len(data) > incidentTraceConfigLimit {
		return IncidentTraceSettings{}, errors.New("incident trace config cannot be read or exceeds 64 KiB")
	}
	raw, err := parseIncidentTraceJSON(data)
	if err != nil {
		return IncidentTraceSettings{}, err
	}
	if !incidentTraceIdentity.MatchString(localVantage) || raw.Vantage != localVantage ||
		(cfg.SmokeSlave != nil && cfg.SmokeSlave.SlaveName != localVantage) {
		return IncidentTraceSettings{}, errors.New("incident trace vantage does not match local process identity")
	}
	timeout, err1 := time.ParseDuration(raw.Timeout)
	dnsTimeout, err2 := time.ParseDuration(raw.DNSTimeout)
	cooldown, err3 := time.ParseDuration(raw.Cooldown)
	if err1 != nil || err2 != nil || err3 != nil ||
		timeout < time.Second || timeout > 30*time.Second ||
		dnsTimeout < 100*time.Millisecond || dnsTimeout > 5*time.Second || dnsTimeout > timeout ||
		cooldown < time.Minute || cooldown > 24*time.Hour ||
		raw.Concurrent < 1 || raw.Concurrent > 2 || raw.History < 1 || raw.History > 128 ||
		raw.Hops < 1 || raw.Hops > 30 || len(raw.Targets) < 1 || len(raw.Targets) > 64 {
		return IncidentTraceSettings{}, errors.New("invalid incident trace limits")
	}
	targets := make(map[string]string, len(raw.Targets))
	for _, path := range raw.Targets {
		if len(path) > 256 || !incidentTracePath.MatchString(path) {
			return IncidentTraceSettings{}, errors.New("invalid incident trace target path")
		}
		if _, exists := targets[path]; exists {
			return IncidentTraceSettings{}, errors.New("duplicate incident trace target")
		}
		source := smokeSourceID(path)
		target, exists := cfg.SmokeTargets[source]
		if !exists || target.Path != path {
			return IncidentTraceSettings{}, fmt.Errorf("unknown incident trace target %q", path)
		}
		settings := cfg.SmokeSenderConfigs[source]
		if _, dynamic := cfg.SmokeDynamicTargets[path]; dynamic ||
			settings == nil || (settings.Probe != "FPing" && settings.Probe != "FPing6") || settings.Host != target.Host {
			return IncidentTraceSettings{}, fmt.Errorf("ineligible incident trace target %q", path)
		}
		matches := 0
		for _, p := range cfg.Probes {
			if p.Name != source {
				continue
			}
			if !p.SmokeMode || len(p.Hosts) != 1 || p.Hosts[0] != target.Host ||
				p.DynamicAddressFile != "" || len(p.CommandArgs) != 0 ||
				p.SmokeOptions.SourceAddress != "" || p.SmokeOptions.Interface != "" ||
				p.SmokeOptions.TOS != "" || p.SmokeOptions.FWMark != "" {
				return IncidentTraceSettings{}, fmt.Errorf("ineligible incident trace target %q", path)
			}
			matches++
		}
		if matches != 1 {
			return IncidentTraceSettings{}, fmt.Errorf("incident trace target %q is not locally monitored", path)
		}
		targets[path] = target.Host
	}
	trace := incidenttrace.Config{Executable: raw.Executable, Targets: targets, Timeout: timeout,
		DNSTimeout: dnsTimeout, Cooldown: cooldown, Concurrent: raw.Concurrent, History: raw.History, Hops: raw.Hops}
	manager, err := incidenttrace.New(trace)
	if err != nil {
		return IncidentTraceSettings{}, fmt.Errorf("invalid incident trace configuration: %w", err)
	}
	manager.Close()
	return IncidentTraceSettings{Vantage: localVantage, Trace: trace}, nil
}

func parseIncidentTraceJSON(data []byte) (incidentTraceJSON, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	first, err := decoder.Token()
	if err != nil || first != json.Delim('{') {
		return incidentTraceJSON{}, errors.New("incident trace config must be a JSON object")
	}
	allowed := map[string]bool{
		"executable": true, "vantage": true, "targets": true, "timeout": true,
		"dns_timeout": true, "cooldown": true, "concurrent": true, "history": true, "hops": true,
	}
	seen := make(map[string]bool, len(allowed))
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || !allowed[key] || seen[key] {
			return incidentTraceJSON{}, errors.New("unknown or duplicate incident trace config field")
		}
		seen[key] = true
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil || bytes.Equal(value, []byte("null")) {
			return incidentTraceJSON{}, errors.New("invalid incident trace config value")
		}
	}
	if _, err := decoder.Token(); err != nil || len(seen) != len(allowed) {
		return incidentTraceJSON{}, errors.New("incomplete incident trace config")
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return incidentTraceJSON{}, errors.New("trailing incident trace config data")
	}
	var raw incidentTraceJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return incidentTraceJSON{}, errors.New("invalid incident trace config value type")
	}
	return raw, nil
}
