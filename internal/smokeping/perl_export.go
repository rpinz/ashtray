package smokeping

import (
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// PerlExportConfig explicitly trusts the receiver to select a pre-provisioned
// executable and data directory on this sender. Generation must be increased
// whenever the exported configuration changes.
//
// Export is limited to 1-1000 distinct static hosts using one homogeneous
// FPing or FPing6 probe, schedule, ping count and supported settings. Sender
// paths must be clean, absolute and contain only ASCII letters, digits,
// underscore, dot, slash and hyphen. Timing values must survive Perl's millisecond truncation.
// Unsupported settings and ambiguous target paths fail receiver startup.
type PerlExportConfig struct {
	Generation int64
	DataDir    string
	Binary     string
}

type perlExport struct {
	generation int64
	body       string
}

type perlExportNode struct {
	host     string
	children map[string]*perlExportNode
}

var perlExportPath = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)
var perlExportHost = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.:-]*$`)
var perlExportNumber = regexp.MustCompile(`^(?:[0-9]+|0x[0-9a-fA-F]+)$`)

func perlQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func perlExportLocalPath(path string) bool {
	return len(path) <= 1024 && perlExportPath.MatchString(path) &&
		filepath.Clean(path) == path && path != "/"
}

func buildPerlExport(options PerlExportConfig, pings map[string]int, configs map[string]*SenderProbeConfig) (*perlExport, error) {
	if options.Generation <= 0 || !perlExportLocalPath(options.DataDir) || !perlExportLocalPath(options.Binary) {
		return nil, errors.New("invalid Perl export generation or sender-local paths")
	}
	if len(pings) == 0 || len(pings) > 1000 || len(configs) != len(pings) {
		return nil, errors.New("Perl export requires 1-1000 fully configured targets")
	}
	paths := make([]string, 0, len(pings))
	for path := range pings {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	root := &perlExportNode{children: make(map[string]*perlExportNode)}
	hosts := make(map[string]bool, len(paths))
	var settings SenderProbeConfig
	var count int
	for i, path := range paths {
		cfg := configs[path]
		if cfg == nil {
			return nil, fmt.Errorf("invalid Perl FPing target %q", path)
		}
		ip := net.ParseIP(cfg.Host)
		source := net.ParseIP(cfg.SourceAddress)
		if len(path) > 1024 || len(cfg.Host) > 253 ||
			(!perlExportHost.MatchString(cfg.Host) && ip == nil) || strings.HasPrefix(cfg.Host, "DYNAMIC") ||
			(cfg.Probe != "FPing" && cfg.Probe != "FPing6") || cfg.Step < 1 || cfg.Step > 86400 ||
			(cfg.SourceAddress != "" && (source == nil ||
				(cfg.Probe == "FPing" && (source.To4() == nil || strings.Contains(cfg.SourceAddress, ":"))))) ||
			(cfg.TOS != "" && !validPerlExportTOS(cfg.TOS)) ||
			(cfg.Offset != "" && validateOffset(cfg.Offset) != nil) ||
			cfg.MinIntervalMillis < 0 || cfg.MinIntervalMillis > 600000 ||
			(cfg.HostIntervalMillis != nil && (*cfg.HostIntervalMillis < 1 || *cfg.HostIntervalMillis > 600000)) ||
			(cfg.TimeoutMillis != nil && (*cfg.TimeoutMillis < 1 || *cfg.TimeoutMillis > 600000)) ||
			!perlMillisExact(cfg.MinIntervalMillis) ||
			(cfg.HostIntervalMillis != nil && !perlMillisExact(*cfg.HostIntervalMillis)) ||
			(cfg.TimeoutMillis != nil && !perlMillisExact(*cfg.TimeoutMillis)) ||
			(cfg.PacketSize != 0 && (cfg.PacketSize < 12 || cfg.PacketSize > 64000)) ||
			(cfg.Protocol != "" && cfg.Protocol != "4" && cfg.Protocol != "6") {
			return nil, fmt.Errorf("invalid Perl FPing target %q", path)
		}
		hostKey := strings.ToLower(cfg.Host)
		if ip != nil {
			hostKey = ip.String()
		}
		if hosts[hostKey] {
			return nil, fmt.Errorf("duplicate Perl FPing host %q", cfg.Host)
		}
		hosts[hostKey] = true
		// Compare against the complete permitted field set so new or unrelated
		// settings cannot silently disappear from the exported configuration.
		allowed := SenderProbeConfig{Host: cfg.Host, Probe: cfg.Probe, Step: cfg.Step, Offset: cfg.Offset,
			Protocol: cfg.Protocol, SourceAddress: cfg.SourceAddress, TOS: cfg.TOS, MinIntervalMillis: cfg.MinIntervalMillis,
			HostIntervalMillis: cfg.HostIntervalMillis, TimeoutMillis: cfg.TimeoutMillis,
			PacketSize: cfg.PacketSize, BlazeMode: cfg.BlazeMode, UseStdout: cfg.UseStdout}
		if !reflect.DeepEqual(*cfg, allowed) {
			return nil, fmt.Errorf("unsupported Perl FPing settings for %q", path)
		}
		allowed.Host = ""
		if i == 0 {
			settings, count = allowed, pings[path]
		} else if count != pings[path] || !reflect.DeepEqual(settings, allowed) {
			return nil, errors.New("Perl export requires homogeneous FPing settings, pings and schedules")
		}
		node := root
		parts := strings.Split(path, "/")
		if len(parts) > 32 {
			return nil, fmt.Errorf("Perl target path too deep: %q", path)
		}
		for _, part := range parts {
			switch part {
			case "host", "probe", "nomasterpoll", "menu", "title", "alerts", "parents", "fetchlength", "slaves":
				return nil, fmt.Errorf("Perl target path collides with reserved field %q", part)
			}
			if node.host != "" {
				return nil, fmt.Errorf("Perl target path overlaps another target: %q", path)
			}
			if node.children[part] == nil {
				node.children[part] = &perlExportNode{children: make(map[string]*perlExportNode)}
			}
			node = node.children[part]
		}
		if len(node.children) != 0 {
			return nil, fmt.Errorf("Perl target path overlaps another target: %q", path)
		}
		node.host = cfg.Host
	}
	offset := settings.Offset
	if offset == "" {
		offset = "random"
	}
	properties := map[string]string{
		"binary": options.Binary, "mininterval": perlSeconds(settings.MinIntervalMillis),
	}
	if settings.HostIntervalMillis != nil {
		properties["hostinterval"] = perlSeconds(*settings.HostIntervalMillis)
	}
	if settings.TimeoutMillis != nil {
		properties["timeout"] = perlSeconds(*settings.TimeoutMillis)
	}
	if settings.PacketSize != 0 {
		properties["packetsize"] = strconv.Itoa(settings.PacketSize)
	}
	if settings.SourceAddress != "" {
		properties["sourceaddress"] = settings.SourceAddress
	}
	if settings.TOS != "" {
		properties["tos"] = settings.TOS
	}
	if settings.Protocol != "" {
		properties["protocol"] = settings.Protocol
	} else if settings.Probe == "FPing6" {
		properties["protocol"] = "6"
	}
	if settings.BlazeMode {
		properties["blazemode"] = "true"
	}
	if settings.UseStdout {
		properties["usestdout"] = "true"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "$VAR1 = {'__last'=>%d,'General'=>{'datadir'=>%s,'offset'=>%s},'Database'=>{'step'=>%d,'pings'=>%d},'Probes'=>{%s=>{",
		options.Generation, perlQuote(options.DataDir), perlQuote(offset), settings.Step, count, perlQuote(settings.Probe))
	keys := make([]string, 0, len(properties))
	for key := range properties {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		fmt.Fprintf(&b, "%s=>%s,", perlQuote(key), perlQuote(properties[key]))
	}
	b.WriteString("}},'Targets'=>")
	writePerlExportNode(&b, root, settings.Probe)
	b.WriteString("};\n")
	if b.Len() > 1<<20 {
		return nil, errors.New("Perl export exceeds size limit")
	}
	return &perlExport{generation: options.Generation, body: b.String()}, nil
}

func validPerlExportTOS(value string) bool {
	if len(value) > 32 || !perlExportNumber.MatchString(value) {
		return false
	}
	base := 10
	if strings.HasPrefix(value, "0x") {
		base, value = 16, value[2:]
	}
	_, err := strconv.ParseUint(value, base, 8)
	return err == nil
}

func perlSeconds(ms int) string {
	return fmt.Sprintf("%d.%03d", ms/1000, ms%1000)
}

// FPing.pm converts seconds back with int(1000 * value), so some decimal
// millisecond values lose one millisecond to floating point truncation.
func perlMillisExact(ms int) bool {
	value, err := strconv.ParseFloat(perlSeconds(ms), 64)
	return err == nil && int(value*1000) == ms
}

func writePerlExportNode(b *strings.Builder, node *perlExportNode, probe string) {
	fmt.Fprintf(b, "{'probe'=>%s,'nomasterpoll'=>'no',", perlQuote(probe))
	if node.host != "" {
		fmt.Fprintf(b, "'host'=>%s,", perlQuote(node.host))
	}
	keys := make([]string, 0, len(node.children))
	for key := range node.children {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		fmt.Fprintf(b, "%s=>", perlQuote(key))
		writePerlExportNode(b, node.children[key], probe)
		b.WriteByte(',')
	}
	b.WriteByte('}')
}
