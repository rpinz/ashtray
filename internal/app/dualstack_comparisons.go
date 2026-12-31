package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/web"
	"golang.org/x/sys/unix"
)

const (
	dualStackFileLimit = 64 << 10
	dualStackPairLimit = 64
)

var dualStackName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type dualStackFile struct {
	Pairs []dualStackPair `json:"pairs"`
}

type dualStackPair struct {
	Name string             `json:"name"`
	IPv4 dualStackReference `json:"ipv4"`
	IPv6 dualStackReference `json:"ipv6"`
}

type dualStackReference struct {
	Target string `json:"target"`
	Sender string `json:"sender"`
}

// LoadSmokeDualStackComparisons validates an explicitly selected JSON file
// against an already loaded native configuration. An empty filename opts out.
// It performs no resolution, probing, archive creation, or Config mutation.
// This initial adapter accepts fixed native FPing/FPing6 targets only.
func LoadSmokeDualStackComparisons(filename string, cfg Config) ([]web.SmokeDualStackComparison, error) {
	if filename == "" {
		return nil, nil
	}
	fd, err := unix.Open(filename, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open dual-stack comparisons: %w", err)
	}
	file := os.NewFile(uintptr(fd), filename)
	defer file.Close()
	return readSmokeDualStackComparisons(file, cfg)
}

func loadNativeSmokeDualStackComparisons(configPath, relativeFile string, cfg Config) ([]web.SmokeDualStackComparison, error) {
	if err := smokeping.ValidateDualStackFilePath(relativeFile); err != nil {
		return nil, err
	}
	dir, err := unix.Open(filepath.Dir(configPath), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open native configuration directory: %w", err)
	}
	defer func() { _ = unix.Close(dir) }()
	components := strings.Split(relativeFile, "/")
	for _, component := range components[:len(components)-1] {
		next, err := unix.Openat(dir, component, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			return nil, fmt.Errorf("open dual-stack directory component %q: %w", component, err)
		}
		_ = unix.Close(dir)
		dir = next
	}
	fd, err := unix.Openat(dir, components[len(components)-1], unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open native dual-stack comparisons: %w", err)
	}
	file := os.NewFile(uintptr(fd), relativeFile)
	defer file.Close()
	return readSmokeDualStackComparisons(file, cfg)
}

func readSmokeDualStackComparisons(file *os.File, cfg Config) ([]web.SmokeDualStackComparison, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat dual-stack comparisons: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > dualStackFileLimit {
		return nil, fmt.Errorf("dual-stack comparisons must be a regular file of at most %d bytes", dualStackFileLimit)
	}
	data, err := io.ReadAll(io.LimitReader(file, dualStackFileLimit+1))
	if err != nil {
		return nil, fmt.Errorf("read dual-stack comparisons: %w", err)
	}
	if len(data) > dualStackFileLimit {
		return nil, fmt.Errorf("dual-stack comparisons exceed %d bytes", dualStackFileLimit)
	}
	return parseSmokeDualStackComparisons(data, cfg)
}

func parseSmokeDualStackComparisons(data []byte, cfg Config) ([]web.SmokeDualStackComparison, error) {
	// encoding/json normally accepts duplicate keys (including case aliases).
	// Reject them before decoding so no identity can silently be overwritten.
	check := json.NewDecoder(bytes.NewReader(data))
	if err := checkDualStackJSON(check, 0); err != nil {
		return nil, fmt.Errorf("parse dual-stack comparisons: %w", err)
	}
	if _, err := check.Token(); err != io.EOF {
		return nil, fmt.Errorf("dual-stack comparisons require a single JSON object")
	}
	var input dualStackFile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return nil, fmt.Errorf("decode dual-stack comparisons: %w", err)
	}
	if len(input.Pairs) == 0 || len(input.Pairs) > dualStackPairLimit {
		return nil, fmt.Errorf("dual-stack comparisons require 1 to %d pairs", dualStackPairLimit)
	}
	paths := make(map[string]string, len(cfg.SmokeTargets))
	for source, target := range cfg.SmokeTargets {
		if previous, exists := paths[target.Path]; exists && previous != source {
			return nil, fmt.Errorf("ambiguous native target path %q", target.Path)
		}
		paths[target.Path] = source
	}
	result := make([]web.SmokeDualStackComparison, 0, len(input.Pairs))
	names := make(map[string]bool, len(input.Pairs))
	pairs := make(map[[4]string]bool, len(input.Pairs))
	for _, pair := range input.Pairs {
		if len(pair.Name) > 128 || !dualStackName.MatchString(pair.Name) || names[pair.Name] {
			return nil, fmt.Errorf("invalid or duplicate dual-stack pair name %q", pair.Name)
		}
		names[pair.Name] = true
		ipv4, err := smokeDualStackMember(cfg, paths, pair.IPv4, 4)
		if err != nil {
			return nil, fmt.Errorf("dual-stack pair %q IPv4: %w", pair.Name, err)
		}
		ipv6, err := smokeDualStackMember(cfg, paths, pair.IPv6, 6)
		if err != nil {
			return nil, fmt.Errorf("dual-stack pair %q IPv6: %w", pair.Name, err)
		}
		identity := [4]string{ipv4.Source, ipv4.Host, ipv6.Source, ipv6.Host}
		if pairs[identity] {
			return nil, fmt.Errorf("duplicate dual-stack archive pair %q", pair.Name)
		}
		pairs[identity] = true
		source := "dualstack_" + base64.RawURLEncoding.EncodeToString([]byte(pair.Name))
		if _, exists := cfg.SmokeTargets[source]; exists {
			return nil, fmt.Errorf("dual-stack pair %q conflicts with a native source", pair.Name)
		}
		for _, comparison := range cfg.SmokeComparisons {
			if comparison.Source == source && comparison.Group == "targets" {
				return nil, fmt.Errorf("dual-stack pair %q conflicts with a comparison", pair.Name)
			}
		}
		for _, plot := range cfg.GroupPlots {
			if plot.Source == source && plot.Name == "targets" {
				return nil, fmt.Errorf("dual-stack pair %q conflicts with a group", pair.Name)
			}
		}
		result = append(result, web.SmokeDualStackComparison{
			Source: source, Group: "targets", Label: pair.Name, IPv4: ipv4, IPv6: ipv6,
		})
	}
	return result, nil
}

func smokeDualStackMember(cfg Config, paths map[string]string, reference dualStackReference, family int) (web.SmokeDualStackMember, error) {
	if !validDualStackTargetPath(reference.Target) {
		return web.SmokeDualStackMember{}, fmt.Errorf("invalid native target path %q", reference.Target)
	}
	if len(reference.Sender) > 128 || !dualStackName.MatchString(reference.Sender) {
		return web.SmokeDualStackMember{}, fmt.Errorf("explicit sender identity is required")
	}
	source, exists := paths[reference.Target]
	if !exists || source != smokeSourceID(reference.Target) {
		return web.SmokeDualStackMember{}, fmt.Errorf("unknown native target %q", reference.Target)
	}
	target := cfg.SmokeTargets[source]
	address, err := netip.ParseAddr(target.Host)
	if err != nil || address.Is4In6() || (family == 4) != address.Is4() {
		return web.SmokeDualStackMember{}, fmt.Errorf("target %q must have a fixed literal IPv%d host", reference.Target, family)
	}
	if _, dynamic := cfg.SmokeDynamicTargets[target.Path]; dynamic {
		return web.SmokeDualStackMember{}, fmt.Errorf("target %q is dynamic", reference.Target)
	}
	outputName := "rrd_" + source
	store, exists := cfg.SmokeRRD[outputName]
	if !exists || store.DynamicAddressFile != "" || !strings.HasSuffix(store.Filename, ".rrd") ||
		store.Step <= 0 || store.Pings < 1 || store.Pings != target.Pings {
		return web.SmokeDualStackMember{}, fmt.Errorf("target %q has no matching fixed native archive", reference.Target)
	}
	hasAverage := false
	for _, archive := range store.Archives {
		hasAverage = hasAverage || strings.HasPrefix(strings.ToUpper(archive), "RRA:AVERAGE:")
	}
	if !hasAverage {
		return web.SmokeDualStackMember{}, fmt.Errorf("target %q requires AVERAGE history", reference.Target)
	}
	settings := cfg.SmokeSenderConfigs[source]
	if settings == nil || settings.Host != target.Host || settings.Step != store.Step ||
		(settings.Probe != "FPing" && settings.Probe != "FPing6") {
		return web.SmokeDualStackMember{}, fmt.Errorf("target %q requires matching native FPing/FPing6 measurement settings", reference.Target)
	}
	protocol := fmt.Sprint(family)
	if (settings.Protocol != "" && settings.Protocol != protocol) ||
		(settings.Probe == "FPing6" && family != 6) {
		return web.SmokeDualStackMember{}, fmt.Errorf("target %q has conflicting probe family settings", reference.Target)
	}
	if reference.Sender == web.SmokeDualStackLocalSender {
		// Presence of the archive alone does not establish a local measurement:
		// nomasterpoll targets still have an RRD and sender configuration.
		localProbe := false
		for _, probe := range cfg.Probes {
			if probe.Name == source && probe.SmokeMode && probe.Count == store.Pings &&
				probe.DynamicAddressFile == "" && len(probe.Hosts) == 1 && probe.Hosts[0] == target.Host &&
				(probe.SmokeOptions.Protocol == "" || probe.SmokeOptions.Protocol == protocol) {
				localProbe = true
			}
		}
		hasOutput := false
		for _, output := range cfg.ProbeOutputs[source] {
			hasOutput = hasOutput || output == outputName
		}
		if !localProbe || !hasOutput {
			return web.SmokeDualStackMember{}, fmt.Errorf("target %q has no matching local probe/archive binding", reference.Target)
		}
	} else {
		_, known := cfg.SmokeNativeSlaves[reference.Sender]
		if cfg.SmokeMaster != nil {
			for _, sender := range cfg.SmokeMaster.Senders {
				known = known || sender.Name == reference.Sender
			}
		}
		assigned := false
		for _, sender := range cfg.SmokeTargetSlaves[source] {
			assigned = assigned || sender == reference.Sender
		}
		if !known || !assigned {
			return web.SmokeDualStackMember{}, fmt.Errorf("sender %q is unknown or not assigned to target %q", reference.Sender, reference.Target)
		}
		source += "~" + reference.Sender
	}
	return web.SmokeDualStackMember{
		Source: source, Host: target.Host, Address: target.Host,
		Sender: reference.Sender, Label: target.Path,
	}, nil
}

func validDualStackTargetPath(path string) bool {
	if path == "" || len(path) > 4096 || filepath.IsAbs(path) {
		return false
	}
	for _, component := range strings.Split(path, "/") {
		if !dualStackName.MatchString(component) {
			return false
		}
	}
	return true
}

// Sender display names are not archive identities. Runtime remote sources use
// the native local source followed by "~" and the configured sender name.
func smokeArchiveSenderIdentity(remoteSource, localSource string) string {
	sender, ok := strings.CutPrefix(remoteSource, localSource+"~")
	if !ok || !dualStackName.MatchString(sender) || sender == web.SmokeDualStackLocalSender {
		return ""
	}
	return sender
}

func checkDualStackJSON(decoder *json.Decoder, depth int) error {
	if depth > 8 {
		return fmt.Errorf("JSON nesting exceeds 8 levels")
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, container := token.(json.Delim)
	if !container {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]bool)
		for decoder.More() {
			token, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := token.(string)
			if !ok {
				return fmt.Errorf("invalid object key")
			}
			key = strings.ToLower(key)
			if seen[key] {
				return fmt.Errorf("duplicate JSON key %q", key)
			}
			seen[key] = true
			if err := checkDualStackJSON(decoder, depth+1); err != nil {
				return err
			}
		}
	case '[':
		for decoder.More() {
			if err := checkDualStackJSON(decoder, depth+1); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unexpected JSON delimiter")
	}
	_, err = decoder.Token()
	return err
}
