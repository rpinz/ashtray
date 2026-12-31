// Package smokeping parses the explicitly supported native configuration subset.
package smokeping

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/mail"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
)

// Target identifies one SmokePing target and its inherited probe.
type Target struct {
	Path, Host, Label, Probe  string
	Dynamic                   bool
	DynamicSecretHash         string
	CertificateWatch          *CertificateWatchTarget
	RawLog                    string
	TraceDestHost             string
	TraceMinTTL, TraceMaxTTL  int
	TraceWait                 float64
	Lookup, Server            string
	DNSTimeout                time.Duration
	DNSRequireNoError         bool
	DNSRequireAnswers         int
	DNSTransport, DNSEndpoint string
	DNSTLSServerName          string
	DNSRecordType             string
	DNSPort                   int
	Curl                      CurlOptions
	AnotherDNS                AnotherDNSOptions
	AnotherSSH                AnotherSSHOptions
	SSH                       SSHOptions
	EchoPing                  EchoPingOptions
	WebProxyFilter            WebProxyFilterOptions
	IRTT                      IRTTOptions
	SipSak                    SipSakOptions
	Port                      int
	Pings                     int
	Alerts                    []string
	Recipients                []AlertRecipient
	Slaves                    []string
	NoMasterPoll              bool
}

// CertificateWatchTarget opts one target into a verified TLS certificate check.
type CertificateWatchTarget struct {
	Path, Host string
	Port       int
	Timeout    time.Duration
	WarnBefore time.Duration
	Interval   time.Duration
}

// TargetNode preserves the native hierarchy, including non-measured groups.
type TargetNode struct {
	Path, Label, Title, Remark string
	Measured, Hidden           bool
}

// TargetHierarchy is a presentation-only tree of links to physical targets.
type TargetHierarchy struct {
	Name, Title string
	Nodes       []HierarchyNode
}

// HierarchyNode represents a virtual branch or a physical target link.
type HierarchyNode struct {
	Path, RealPath, Label, Title, Remark string
	Measured, Hidden                     bool
}

// AlertRecipient identifies a program or an email address.
type AlertRecipient struct {
	Command string
	Email   string
}

// Alert describes one supported SmokePing detector.
type Alert struct {
	Name, Type, Comment, PatternText string
	Pattern                          Pattern
	Matcher                          *Matcher
	Recipients                       []AlertRecipient
	EdgeTrigger                      bool
	Priority                         int
}

// ProbeConfig contains supported settings for a native SmokePing probe.
type ProbeConfig struct {
	Binary             string
	SSHInitHost        string
	SendEmail          SendEmailOptions
	Qstat              QstatOptions
	WebProxyFilter     WebProxyFilterOptions
	RemoteBinary       string
	RemoteHost         string
	RemoteUser         string
	RemotePort         int
	Offset             string
	Protocol           string
	SourceAddress      string
	Interface          string
	TOS                string
	FWMark             string
	Step               int
	Pings              int
	MinIntervalMillis  int
	HostIntervalMillis *int
	TimeoutMillis      *int
	ProcessTimeout     time.Duration
	PacketSize         int
	BlazeMode          bool
	NFSTCP             bool
	UseStdout          bool
}

// NativeSlave contains the supported settings from a Slaves section.
type NativeSlave struct {
	DisplayName, Location, Color string
	BinaryOverrides              map[string]string
	ProbeOffsetOverrides         map[string]string
	ProbeStepOverrides           map[string]int
}

// Config contains the supported SmokePing configuration.
type Config struct {
	DataDir              string
	DualStackFile        string
	DynamicDir           string
	LiteralSearch        bool
	GraphTextColor       *[3]byte
	GraphBorderColor     *[3]byte
	GraphBackgroundColor *[3]byte
	GraphNoBorders       bool
	OverviewRange        string
	OverviewMaxRTT       float64
	OverviewMedianColor  *[3]byte
	MultihostColors      [][3]byte
	OverviewTimeFormat   string
	OverviewWidth        int
	OverviewHeight       int
	DetailRanges         []DetailRange
	DetailWidth          int
	DetailHeight         int
	DetailMaxRTT         float64
	DetailNoDataColor    *[3]byte
	DetailTimeFormat     string
	DetailLossBackground bool
	DetailLossColors     []DetailLossColor
	DetailUptimeColors   []DetailUptimeColor
	DetailLogarithmic    bool
	UnisonTolerance      float64
	Sendmail             string
	MailHosts            []string
	MailUser             string
	MailPass             string
	AlertWebhookFile     string
	AlertFrom            string
	SenderStaleAfter     time.Duration
	SenderSilenceAlert   bool
	Step                 int
	Offset               string
	SerialProbes         bool
	SyslogFacility       string
	SyslogPriority       string
	ChartsMenu           string
	ChartsTitle          string
	Charts               []Chart
	Comparisons          []ComparisonTarget
	Pings                int
	Probes               map[string]*ProbeConfig
	Archives             []string
	Targets              []Target
	CertificateWatches   []CertificateWatchTarget
	TargetNodes          []TargetNode
	Hierarchies          []TargetHierarchy
	Alerts               map[string]Alert
	AlertRecipients      []AlertRecipient
	Warnings             []string
	TargetTitle          string
	TargetRemark         string
	HasSlaveAssignments  bool
	SlaveSecrets         string
	Slaves               map[string]NativeSlave
}

type node struct {
	path, probe, host, menu, title, remark               string
	dynamicSecretHash                                    string
	alerts, alertee, slaves, noMasterPoll, hide, parents string
	lookup, server                                       string
	traceDestHost, traceMinTTL, traceMaxTTL, traceWait   string
	port                                                 string
	pings                                                int
	rawLog                                               string
	certificateWatch                                     map[string]string
	references                                           []TargetReference
	curl                                                 map[string]string
	anotherDNS                                           map[string]string
	anotherSSH                                           map[string]string
	ssh                                                  map[string]string
	echoPing                                             map[string]string
	irtt                                                 map[string]string
	sipSak                                               map[string]string
	webProxyFilter                                       map[string]string
	parent                                               *node
	keys                                                 map[string]bool
}

func resolvedCertificateWatchSettings(target *node) map[string]string {
	var ancestors []*node
	for current := target; current != nil; current = current.parent {
		ancestors = append(ancestors, current)
	}
	settings := make(map[string]string)
	for i := len(ancestors) - 1; i >= 0; i-- {
		current := ancestors[i]
		if value, ok := current.certificateWatch["certificate_watch"]; ok {
			if value == "no" {
				delete(settings, "certificate_port")
				delete(settings, "certificate_timeout")
				delete(settings, "certificate_warn_days")
				delete(settings, "certificate_interval")
			}
			settings["certificate_watch"] = value
		}
		for _, key := range []string{"certificate_port", "certificate_timeout", "certificate_warn_days", "certificate_interval"} {
			if value, ok := current.certificateWatch[key]; ok {
				settings[key] = value
			}
		}
	}
	return settings
}

var safeName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
var remoteArgument = regexp.MustCompile(`^[A-Za-z0-9_./:-]+$`)
var offsetValue = regexp.MustCompile(`^(\d+%|random)$`)
var senderColor = regexp.MustCompile(`^[0-9a-fA-F]{6}$`)
var executablePath = regexp.MustCompile(`^/[A-Za-z0-9_./+-]+$`)
var secondsValue = regexp.MustCompile(`^(\d*\.)?\d+$`)

func validateOffset(value string) error {
	if !offsetValue.MatchString(value) {
		return errors.New("expected random or an integer percentage")
	}
	if value != "random" {
		if _, err := strconv.ParseUint(strings.TrimSuffix(value, "%"), 10, 64); err != nil {
			return errors.New("percentage is too large")
		}
	}
	return nil
}

var digitsValue = regexp.MustCompile(`^\d+$`)
var placeholderValue = regexp.MustCompile(`@[A-Za-z0-9_]+@`)

func parseCertificateWatch(settings map[string]string, path, host string, dynamic, hasAlerts bool) (*CertificateWatchTarget, error) {
	enabled := settings["certificate_watch"]
	if enabled == "" {
		enabled = "no"
	}
	if enabled != "yes" && enabled != "no" {
		return nil, errors.New("certificate_watch must be yes or no")
	}
	if enabled == "no" {
		if settings["certificate_port"] != "" || settings["certificate_timeout"] != "" ||
			settings["certificate_warn_days"] != "" || settings["certificate_interval"] != "" {
			return nil, errors.New("certificate options require certificate_watch = yes")
		}
		return nil, nil
	}
	if dynamic {
		return nil, errors.New("certificate checks do not support dynamic targets")
	}
	if err := validateCertificateHost(host); err != nil {
		return nil, err
	}
	if !hasAlerts {
		return nil, errors.New("certificate checks require target alerts to use configured notification channels")
	}

	result := &CertificateWatchTarget{
		Path: path, Host: host, Port: 443, Timeout: 5 * time.Second,
		WarnBefore: 30 * 24 * time.Hour, Interval: time.Hour,
	}
	if raw := settings["certificate_port"]; raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || !digitsValue.MatchString(raw) || port < 1 || port > 65535 {
			return nil, errors.New("certificate_port must be between 1 and 65535")
		}
		result.Port = port
	}
	if raw := settings["certificate_timeout"]; raw != "" {
		seconds, err := strconv.ParseFloat(raw, 64)
		if err != nil || !secondsValue.MatchString(raw) || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0.001 || seconds > 30 {
			return nil, errors.New("certificate_timeout must be between 0.001 and 30 seconds")
		}
		result.Timeout = time.Duration(seconds * float64(time.Second))
	}
	if raw := settings["certificate_warn_days"]; raw != "" {
		days, err := strconv.Atoi(raw)
		if err != nil || !digitsValue.MatchString(raw) || days < 1 || days > 3650 {
			return nil, errors.New("certificate_warn_days must be between 1 and 3650")
		}
		result.WarnBefore = time.Duration(days) * 24 * time.Hour
	}
	if raw := settings["certificate_interval"]; raw != "" {
		seconds, err := strconv.Atoi(raw)
		if err != nil || !digitsValue.MatchString(raw) || seconds < 60 || seconds > 86400 {
			return nil, errors.New("certificate_interval must be between 60 and 86400 seconds")
		}
		result.Interval = time.Duration(seconds) * time.Second
	}
	return result, nil
}

func validateCertificateHost(host string) error {
	if net.ParseIP(host) != nil {
		return nil
	}
	if host == "" || len(host) > 253 || strings.ContainsAny(host, " \t\r\n\x00/:@?#[]\\%") {
		return errors.New("certificate host must be a plain DNS name or IP address without a port")
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return errors.New("certificate host must be a plain DNS name or IP address without a port")
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') &&
				!(r >= '0' && r <= '9') && r != '-' {
				return errors.New("certificate host must be a plain DNS name or IP address without a port")
			}
		}
	}
	return nil
}

// Parse parses a restricted SmokePing configuration and rejects unsupported behavior.
func Parse(input io.Reader) (Config, error) {
	limited := &io.LimitedReader{R: input, N: (4 << 20) + 1}
	lines, err := readConfigLines(limited, "")
	if err != nil {
		return Config{}, err
	}
	if limited.N == 0 {
		return Config{}, errors.New("SmokePing configuration exceeds 4 MiB")
	}
	lines, err = expandDefines(lines)
	if err != nil {
		return Config{}, err
	}
	return parseLines(lines)
}

func parseLines(lines []configLine) (Config, error) {
	cfg := Config{Probes: make(map[string]*ProbeConfig)}
	sections := make(map[string]bool)
	global := make(map[string]map[string]bool)
	probeKeys := make(map[string]map[string]bool)
	slaveKeys := make(map[string]map[string]bool)
	slaveOverrides := make(map[string]bool)
	root := &node{keys: make(map[string]bool)}
	stack := []*node{root}
	var nodes []*node
	paths := make(map[string]bool)
	type alertConfig struct {
		values map[string]string
	}
	alerts := make(map[string]*alertConfig)
	alertGlobals := make(map[string]string)
	var section, subsection string
	var inSlaveOverride bool
	var detailSeen, overviewSeen bool
	var lossColorsSeen, uptimeColorsSeen bool
	var chartsSeen, multihostSeen bool
	var hierarchiesSeen bool
	hierarchyKeys := make(map[string]map[string]bool)
	chartKeys := make(map[string]map[string]bool)
	chartsKeys := make(map[string]bool)
	detailKeys := make(map[string]bool)
	overviewKeys := make(map[string]bool)
	multihostKeys := make(map[string]bool)
	dynamicDirExplicit := false
	for _, entry := range lines {
		line := entry.text
		fail := func(format string, args ...any) (Config, error) {
			if entry.file != "" {
				return Config{}, fmt.Errorf("%s:%d: %s", entry.file, entry.number, fmt.Sprintf(format, args...))
			}
			return Config{}, fmt.Errorf("line %d: %s", entry.number, fmt.Sprintf(format, args...))
		}
		if strings.HasPrefix(line, "***") {
			if len(line) < 6 || !strings.HasSuffix(line, "***") {
				return fail("invalid section header")
			}
			name := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "***"), "***"))
			if name != "General" && name != "Database" && name != "Probes" && name != "Targets" && name != "Alerts" && name != "Slaves" && name != "Presentation" {
				return fail("unsupported section %q", name)
			}
			if sections[name] {
				return fail("duplicate section %q", name)
			}
			sections[name], section, subsection = true, name, ""
			inSlaveOverride = false
			global[name] = make(map[string]bool)
			continue
		}
		if strings.HasPrefix(line, "+") {
			depth := len(line) - len(strings.TrimLeft(line, "+"))
			name := strings.TrimSpace(line[depth:])
			if !safeName.MatchString(name) {
				return fail("unsupported section name %q", name)
			}
			if section == "Probes" {
				if depth != 1 || (name != "FPing" && name != "FPing6" && name != "RemoteFPing" && name != "NFSping" && name != "DNS" && name != "AnotherDNS" && name != "AnotherSSH" && name != "SSH" && !IsEchoPing(name) && name != "Curl" && name != "AnotherCurl" && name != "TCPPing" && name != "TraceroutePing" && name != "Qstat" && name != "IRTT" && name != "SipSak" && name != "WebProxyFilter" && name != "SendEmail") || cfg.Probes[name] != nil {
					return fail("unsupported or duplicate probe %q", name)
				}
				subsection = name
				probe := &ProbeConfig{MinIntervalMillis: 10}
				if name == "SendEmail" {
					probe.SendEmail.Subject = "Test"
				}
				if name == "SipSak" {
					probe.Binary = "/usr/bin/sipsak"
				}
				if name == "IRTT" {
					probe.Binary = "/usr/bin/irtt"
				}
				if name == "Qstat" {
					probe.Qstat.Game, probe.Qstat.Timeout = "q3s", "5"
				}
				if name == "Curl" || name == "AnotherCurl" {
					probe.Binary = "/usr/bin/curl"
				}
				if IsEchoPing(name) {
					probe.Binary = "/usr/bin/echoping"
				}
				if name == "SSH" {
					probe.Binary = "/usr/bin/ssh-keyscan"
				}
				if name == "WebProxyFilter" {
					options, err := parseWebProxyFilterProbeDefaults(nil)
					if err != nil {
						return fail("invalid WebProxyFilter defaults: %v", err)
					}
					probe.WebProxyFilter = options
				}
				if name == "FPing6" {
					probe.Protocol = "6"
				}
				cfg.Probes[name] = probe
				probeKeys[name] = make(map[string]bool)
			} else if section == "Alerts" {
				if depth != 1 || alerts[name] != nil {
					return fail("invalid or duplicate alert %q", name)
				}
				subsection = name
				alerts[name] = &alertConfig{values: make(map[string]string)}
			} else if section == "Slaves" {
				if depth == 2 && name == "override" && subsection != "" {
					if slaveOverrides[subsection] {
						return fail("duplicate override section for sender %q", subsection)
					}
					slaveOverrides[subsection] = true
					inSlaveOverride = true
					continue
				}
				if depth != 1 || slaveKeys[name] != nil || len(slaveKeys) >= 64 {
					return fail("invalid or duplicate sender %q", name)
				}
				subsection = name
				inSlaveOverride = false
				slaveKeys[name] = make(map[string]bool)
				if cfg.Slaves == nil {
					cfg.Slaves = make(map[string]NativeSlave)
				}
				cfg.Slaves[name] = NativeSlave{}
			} else if section == "Presentation" {
				if depth == 2 && name == "uptime_colors" && (subsection == "detail" || subsection == "detail.loss_colors" || subsection == "detail.uptime_colors") {
					if uptimeColorsSeen {
						return fail("duplicate Presentation detail uptime_colors")
					}
					uptimeColorsSeen = true
					subsection = "detail.uptime_colors"
					continue
				}
				if depth == 2 && name == "loss_colors" && (subsection == "detail" || subsection == "detail.loss_colors" || subsection == "detail.uptime_colors") {
					if lossColorsSeen {
						return fail("duplicate Presentation detail loss_colors")
					}
					lossColorsSeen = true
					subsection = "detail.loss_colors"
					continue
				}
				if depth == 2 && (subsection == "hierarchies" || strings.HasPrefix(subsection, "hierarchies.")) {
					if hierarchyKeys[name] != nil || len(cfg.Hierarchies) >= 64 {
						return fail("duplicate or excessive Presentation hierarchy %q", name)
					}
					hierarchyKeys[name] = make(map[string]bool)
					cfg.Hierarchies = append(cfg.Hierarchies, TargetHierarchy{Name: name})
					subsection = "hierarchies." + name
					continue
				}
				if depth == 2 && (subsection == "charts" || strings.HasPrefix(subsection, "charts.")) {
					if chartKeys[name] != nil || len(cfg.Charts) >= 64 {
						return fail("duplicate or excessive Presentation chart %q", name)
					}
					chartKeys[name] = make(map[string]bool)
					cfg.Charts = append(cfg.Charts, Chart{Name: name})
					subsection = "charts." + name
					continue
				}
				if depth != 1 || (name != "detail" && name != "overview" && name != "charts" && name != "multihost" && name != "hierarchies") || (name == "detail" && detailSeen) || (name == "overview" && overviewSeen) || (name == "charts" && chartsSeen) || (name == "multihost" && multihostSeen) || (name == "hierarchies" && hierarchiesSeen) {
					return fail("unsupported or duplicate Presentation subsection %q", name)
				}
				if name == "detail" {
					detailSeen = true
				} else if name == "overview" {
					overviewSeen = true
				} else if name == "charts" {
					chartsSeen = true
				} else if name == "hierarchies" {
					hierarchiesSeen = true
				} else {
					multihostSeen = true
				}
				subsection = name
			} else if section == "Targets" {
				if depth >= len(stack)+1 {
					return fail("target hierarchy skips a level")
				}
				stack = stack[:depth]
				parent := stack[depth-1]
				path := name
				if parent.path != "" {
					path = parent.path + "/" + name
				}
				if paths[path] {
					return fail("duplicate target %q", path)
				}
				if len(nodes) >= 1000 {
					return fail("more than 1000 target sections are not supported")
				}
				paths[path] = true
				child := &node{path: path, parent: parent, keys: make(map[string]bool)}
				nodes = append(nodes, child)
				stack = append(stack, child)
			} else {
				return fail("unexpected subsection")
			}
			continue
		}
		if section == "Presentation" && subsection == "detail.uptime_colors" {
			match := detailLossColorRowPattern.FindStringSubmatch(line)
			if match == nil || len(cfg.DetailUptimeColors) >= 64 {
				return fail("invalid or excessive detail uptime color row %q", line)
			}
			threshold, err := strconv.ParseFloat(match[1], 64)
			if err != nil || math.IsInf(threshold, 0) || threshold > 1e12 {
				return fail("invalid detail uptime threshold")
			}
			for _, existing := range cfg.DetailUptimeColors {
				if existing.Threshold == threshold {
					return fail("duplicate detail uptime threshold")
				}
			}
			color, err := parsePresentationColor(match[2])
			if err != nil {
				return fail("invalid detail uptime color")
			}
			label := match[3]
			if label == "" {
				label = match[4]
			}
			if len(label) > 120 {
				return fail("detail uptime label exceeds 120 bytes")
			}
			cfg.DetailUptimeColors = append(cfg.DetailUptimeColors, DetailUptimeColor{Threshold: threshold, Color: *color, Label: label})
			continue
		}
		if section == "Presentation" && subsection == "detail.loss_colors" {
			match := detailLossColorRowPattern.FindStringSubmatch(line)
			if match == nil || len(cfg.DetailLossColors) >= 64 {
				return fail("invalid or excessive detail loss color row %q", line)
			}
			threshold, err := strconv.ParseFloat(match[1], 64)
			if err != nil || math.IsInf(threshold, 0) || threshold > 1e9 {
				return fail("invalid detail loss threshold")
			}
			for _, existing := range cfg.DetailLossColors {
				if existing.Threshold == threshold {
					return fail("duplicate detail loss threshold")
				}
			}
			color, err := parsePresentationColor(match[2])
			if err != nil {
				return fail("invalid detail loss color")
			}
			label := match[3]
			if label == "" {
				label = match[4]
			}
			if len(label) > 120 {
				return fail("detail loss label exceeds 120 bytes")
			}
			cfg.DetailLossColors = append(cfg.DetailLossColors, DetailLossColor{Threshold: threshold, Color: *color, Label: label})
			continue
		}
		if section == "Presentation" && subsection == "detail" && (!strings.Contains(line, "=") || strings.HasPrefix(line, `"`)) {
			match := detailRowPattern.FindStringSubmatch(line)
			if match == nil || len(cfg.DetailRanges) >= 16 {
				return fail("invalid or excessive detail graph row %q", line)
			}
			label := match[1]
			if label == "" {
				label = match[2]
			}
			if len(label) > 120 {
				return fail("detail graph label exceeds 120 bytes")
			}
			if _, err := ParseDetailRange(match[3]); err != nil {
				return fail("%v", err)
			}
			cfg.DetailRanges = append(cfg.DetailRanges, DetailRange{Label: label, Range: match[3]})
			continue
		}
		if section == "Database" && !strings.Contains(line, "=") {
			fields := strings.Fields(line)
			if len(fields) != 4 || (fields[0] != "AVERAGE" && fields[0] != "MIN" && fields[0] != "MAX" && fields[0] != "LAST") {
				return fail("invalid RRD archive %q", line)
			}
			xff, err := strconv.ParseFloat(fields[1], 64)
			if err != nil || math.IsNaN(xff) || xff < 0 || xff > 1 {
				return fail("invalid RRD archive xff")
			}
			for _, field := range fields[2:] {
				n, err := strconv.Atoi(field)
				if err != nil || n <= 0 {
					return fail("invalid RRD archive size")
				}
			}
			cfg.Archives = append(cfg.Archives, "RRA:"+strings.Join(fields, ":"))
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || key == "" || (value == "" && !(section == "Targets" && key == "slaves")) || section == "" || placeholderValue.MatchString(value) {
			if section == "General" && strings.HasPrefix(line, "mailpass") {
				return fail("invalid or unsupported mailpass assignment")
			}
			if section == "General" && strings.HasPrefix(line, "alert_webhook_file") {
				return fail("invalid or unsupported alert_webhook_file assignment")
			}
			return fail("invalid or unsupported assignment %q", line)
		}
		keys := global[section]
		if section == "Presentation" && subsection == "detail" {
			keys = detailKeys
		}
		if section == "Presentation" && subsection == "overview" {
			keys = overviewKeys
		}
		if section == "Presentation" && subsection == "multihost" {
			keys = multihostKeys
		}
		if section == "Presentation" && subsection == "charts" {
			keys = chartsKeys
		}
		if section == "Presentation" && strings.HasPrefix(subsection, "charts.") {
			keys = chartKeys[strings.TrimPrefix(subsection, "charts.")]
		}
		if section == "Presentation" && strings.HasPrefix(subsection, "hierarchies.") {
			keys = hierarchyKeys[strings.TrimPrefix(subsection, "hierarchies.")]
		}
		if section == "Targets" {
			keys = stack[len(stack)-1].keys
		}
		if section == "Probes" && subsection != "" {
			keys = probeKeys[subsection]
		}
		if section == "Slaves" && subsection != "" {
			if inSlaveOverride {
				keys = nil
			} else {
				keys = slaveKeys[subsection]
			}
		}
		if section == "Alerts" && subsection != "" {
			if _, duplicate := alerts[subsection].values[key]; duplicate {
				return fail("duplicate setting %q", key)
			}
			keys = nil
		}
		if keys != nil && keys[key] {
			return fail("duplicate setting %q", key)
		}
		if keys != nil {
			keys[key] = true
		}
		switch section {
		case "Presentation":
			if strings.HasPrefix(subsection, "hierarchies.") {
				if key != "title" || len(value) > 256 {
					return fail("unsupported or invalid Presentation hierarchy setting %q", key)
				}
				cfg.Hierarchies[len(cfg.Hierarchies)-1].Title = value
			} else if subsection == "hierarchies" {
				return fail("unsupported Presentation hierarchies setting %q", key)
			} else if subsection == "charts" {
				switch key {
				case "menu":
					cfg.ChartsMenu = value
				case "title":
					cfg.ChartsTitle = value
				default:
					return fail("unsupported Presentation charts setting %q", key)
				}
			} else if strings.HasPrefix(subsection, "charts.") {
				chart := &cfg.Charts[len(cfg.Charts)-1]
				switch key {
				case "menu":
					chart.Menu = value
				case "title":
					chart.Title = value
				case "sorter":
					sorter, entries, err := parseChartSorter(value)
					if err != nil {
						return fail("invalid Presentation chart sorter: %v", err)
					}
					chart.Sorter, chart.Entries = sorter, entries
				case "format":
					if len(value) > 256 || !chartFormat.MatchString(value) {
						return fail("unsupported Presentation chart format")
					}
					chart.Format = value
				default:
					return fail("unsupported Presentation chart setting %q", key)
				}
			} else if subsection == "multihost" {
				if key != "colors" {
					return fail("unsupported Presentation multihost setting %q", key)
				}
				fields := strings.Split(value, " ")
				if len(fields) == 0 || len(fields) > 32 {
					return fail("invalid Presentation multihost colors")
				}
				for _, field := range fields {
					color, err := parsePresentationColor(field)
					if err != nil {
						return fail("invalid Presentation multihost colors")
					}
					cfg.MultihostColors = append(cfg.MultihostColors, *color)
				}
			} else if subsection == "overview" {
				switch key {
				case "range":
					if _, err := ParseDetailRange(value); err != nil {
						return fail("invalid Presentation overview range: %v", err)
					}
					cfg.OverviewRange = value
				case "median_color":
					color, err := parsePresentationColor(value)
					if err != nil {
						return fail("invalid Presentation overview median_color")
					}
					cfg.OverviewMedianColor = color
				case "max_rtt":
					n, err := strconv.ParseFloat(value, 64)
					if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > math.MaxFloat64/1000 {
						return fail("invalid Presentation overview max_rtt")
					}
					cfg.OverviewMaxRTT = n
				case "strftime":
					if _, err := FormatPresentationTime(value, time.Unix(0, 0).UTC()); err != nil {
						return fail("invalid Presentation overview strftime: %v", err)
					}
					cfg.OverviewTimeFormat = value
				case "width", "height":
					n, err := strconv.Atoi(value)
					if err != nil || n < 10 || n > 4096 {
						return fail("invalid Presentation overview %s", key)
					}
					if key == "width" {
						cfg.OverviewWidth = n
					} else {
						cfg.OverviewHeight = n
					}
				default:
					return fail("unsupported Presentation overview setting %q", key)
				}
			} else if subsection == "detail" {
				if key == "logarithmic" {
					if value != "yes" && value != "no" {
						return fail("invalid Presentation detail logarithmic setting %q", value)
					}
					cfg.DetailLogarithmic = value == "yes"
					break
				}
				if key == "max_rtt" {
					n, err := strconv.ParseFloat(value, 64)
					if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > math.MaxFloat64/1000 {
						return fail("invalid Presentation detail max_rtt")
					}
					cfg.DetailMaxRTT = n
					break
				}
				if key == "loss_background" {
					if value != "yes" && value != "no" {
						return fail("invalid Presentation detail loss_background")
					}
					cfg.DetailLossBackground = value == "yes"
					break
				}
				if key == "nodata_color" {
					color, err := parsePresentationColor(value)
					if err != nil {
						return fail("invalid Presentation detail nodata_color")
					}
					cfg.DetailNoDataColor = color
					break
				}
				if key == "strftime" {
					if _, err := FormatPresentationTime(value, time.Unix(0, 0).UTC()); err != nil {
						return fail("invalid Presentation detail strftime: %v", err)
					}
					cfg.DetailTimeFormat = value
					break
				}
				if key == "unison_tolerance" {
					n, err := strconv.ParseFloat(value, 64)
					if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n <= 1 {
						return fail("invalid Presentation detail unison_tolerance")
					}
					cfg.UnisonTolerance = n
					break
				}
				n, err := strconv.Atoi(value)
				if (key != "width" && key != "height") || err != nil || n < 1 || n > 4096 {
					return fail("unsupported or invalid Presentation detail setting %q", key)
				}
				if key == "width" {
					cfg.DetailWidth = n
				} else {
					cfg.DetailHeight = n
				}
			} else {
				switch key {
				case "colortext", "colorborder", "colorbackground":
					color, err := parsePresentationColor(value)
					if err != nil {
						return fail("invalid Presentation.%s", key)
					}
					switch key {
					case "colortext":
						cfg.GraphTextColor = color
					case "colorborder":
						cfg.GraphBorderColor = color
					case "colorbackground":
						cfg.GraphBackgroundColor = color
					}
				case "literalsearch":
					if value != "yes" && value != "no" {
						return fail("invalid Presentation.literalsearch")
					}
					cfg.LiteralSearch = value == "yes"
				case "template":
					cfg.Warnings = append(cfg.Warnings, "SmokePing Presentation.template is not used by the Go HTMX dashboard")
				case "charset":
					if !strings.EqualFold(value, "utf-8") {
						return fail("only UTF-8 Presentation.charset is supported")
					}
				case "htmltitle":
					if value != "yes" && value != "no" {
						return fail("invalid Presentation.htmltitle")
					}
					if value == "no" {
						cfg.Warnings = append(cfg.Warnings, "SmokePing Presentation.htmltitle = no is not used; the Go dashboard renders headings as HTML")
					}
				case "graphborders":
					if value != "yes" && value != "no" {
						return fail("invalid Presentation.graphborders")
					}
					cfg.GraphNoBorders = value == "no"
				default:
					return fail("unsupported or invalid Presentation setting %q", key)
				}
			}
		case "Slaves":
			if subsection == "" {
				if key != "secrets" {
					return fail("unsupported Slaves setting %q", key)
				}
				cfg.SlaveSecrets = value
			} else {
				slave := cfg.Slaves[subsection]
				if inSlaveOverride {
					parts := strings.Split(key, ".")
					if len(parts) != 3 || parts[0] != "Probes" || !safeName.MatchString(parts[1]) || (parts[2] != "binary" && parts[2] != "offset" && parts[2] != "step") {
						return fail("unsupported sender override %q", key)
					}
					if parts[2] == "binary" {
						if !executablePath.MatchString(value) || value == "/" || filepath.Clean(value) != value {
							return fail("invalid sender override binary path for %q", parts[1])
						}
						if slave.BinaryOverrides == nil {
							slave.BinaryOverrides = make(map[string]string)
						}
						if _, exists := slave.BinaryOverrides[parts[1]]; exists {
							return fail("duplicate sender override %q", key)
						}
						slave.BinaryOverrides[parts[1]] = value
					} else if parts[2] == "offset" {
						if err := validateOffset(value); err != nil {
							return fail("invalid sender override offset for %q: %v", parts[1], err)
						}
						if slave.ProbeOffsetOverrides == nil {
							slave.ProbeOffsetOverrides = make(map[string]string)
						}
						if _, exists := slave.ProbeOffsetOverrides[parts[1]]; exists {
							return fail("duplicate sender override %q", key)
						}
						slave.ProbeOffsetOverrides[parts[1]] = value
					} else {
						step, err := strconv.Atoi(value)
						if err != nil || !digitsValue.MatchString(value) || step < 1 || step > math.MaxInt32/2 {
							return fail("invalid sender override step for %q", parts[1])
						}
						if slave.ProbeStepOverrides == nil {
							slave.ProbeStepOverrides = make(map[string]int)
						}
						if _, exists := slave.ProbeStepOverrides[parts[1]]; exists {
							return fail("duplicate sender override %q", key)
						}
						slave.ProbeStepOverrides[parts[1]] = step
					}
					cfg.Slaves[subsection] = slave
					break
				}
				switch key {
				case "display_name":
					slave.DisplayName = value
				case "location":
					slave.Location = value
				case "color":
					if !senderColor.MatchString(value) {
						return fail("invalid sender color")
					}
					slave.Color = value
				default:
					return fail("unsupported sender setting %q", key)
				}
				cfg.Slaves[subsection] = slave
			}
		case "General":
			switch key {
			case "datadir":
				cfg.DataDir = value
			case "dualstack_file":
				if err := ValidateDualStackFilePath(value); err != nil {
					return fail("invalid General.dualstack_file: %v", err)
				}
				cfg.DualStackFile = value
			case "sender_stale_after":
				seconds, err := strconv.Atoi(value)
				if err != nil || !digitsValue.MatchString(value) || seconds < 1 || seconds > int(MaxSenderFreshnessThreshold/time.Second) {
					return fail("General.sender_stale_after must be between 1 and 2592000 seconds")
				}
				cfg.SenderStaleAfter = time.Duration(seconds) * time.Second
			case "sender_silence_alert":
				if value != "yes" && value != "no" {
					return fail("General.sender_silence_alert must be yes or no")
				}
				cfg.SenderSilenceAlert = value == "yes"
			case "piddir":
				cfg.Warnings = append(cfg.Warnings, "SmokePing piddir is not used; the Go process uses its own PID file")
			case "owner", "contact", "imgcache", "imgurl", "cgiurl", "pagedir":
				cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("SmokePing General.%s is not used by the Go dashboard", key))
			case "dyndir":
				cfg.DynamicDir = value
				dynamicDirExplicit = true
			case "smokemail", "tmail", "display_name":
				cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("SmokePing General.%s is not used by the Go runtime", key))
			case "concurrentprobes":
				if value != "yes" && value != "no" {
					return fail("General.concurrentprobes must be yes or no")
				}
				cfg.SerialProbes = value == "no"
				if !cfg.SerialProbes {
					cfg.Warnings = append(cfg.Warnings, "SmokePing probes and targets are scheduled independently by the Go runtime")
				}
			case "syslogfacility":
				cfg.SyslogFacility = value
			case "syslogpriority":
				cfg.SyslogPriority = value
			case "offset":
				if err := validateOffset(value); err != nil {
					return fail("invalid General.offset: %v", err)
				}
				cfg.Offset = value
			case "changeprocessnames", "changecgiprogramname":
				if value != "yes" && value != "no" {
					return fail("invalid General.%s", key)
				}
				cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("SmokePing General.%s is not used by the Go runtime", key))
			case "linkstyle":
				if value != "relative" && value != "absolute" && value != "original" {
					return fail("invalid General.linkstyle")
				}
				cfg.Warnings = append(cfg.Warnings, "SmokePing General.linkstyle is not used by the Go dashboard")
			case "sendmail":
				cfg.Sendmail = value
			case "mailhost":
				hosts, err := parseMailHosts(value)
				if err != nil {
					return fail("invalid General.mailhost: %v", err)
				}
				cfg.MailHosts = hosts
			case "mailuser":
				cfg.MailUser = value
			case "mailpass":
				cfg.MailPass = value
			case "alert_webhook_file":
				if len(value) > 4096 || strings.ContainsAny(value, "\x00\r\n") {
					return fail("invalid General.alert_webhook_file")
				}
				cfg.AlertWebhookFile = value
			default:
				return fail("unsupported General setting %q", key)
			}
		case "Database":
			n, err := strconv.Atoi(value)
			if err != nil || n <= 0 {
				return fail("invalid Database setting %q", key)
			}
			switch key {
			case "step":
				cfg.Step = n
			case "pings":
				cfg.Pings = n
			default:
				return fail("unsupported Database setting %q", key)
			}
		case "Probes":
			if subsection == "DNS" || subsection == "AnotherDNS" || subsection == "AnotherSSH" || subsection == "SSH" || IsEchoPing(subsection) || subsection == "Curl" || subsection == "AnotherCurl" || subsection == "TCPPing" || subsection == "TraceroutePing" || subsection == "Qstat" || subsection == "IRTT" || subsection == "SipSak" || subsection == "WebProxyFilter" || subsection == "SendEmail" {
				probe := cfg.Probes[subsection]
				if subsection == "SendEmail" && (key == "from" || key == "to" || key == "subject" || key == "bodysize") {
					switch key {
					case "from":
						probe.SendEmail.From = value
					case "to":
						probe.SendEmail.To = value
					case "subject":
						probe.SendEmail.Subject = value
					case "bodysize":
						n, err := strconv.Atoi(value)
						if err != nil || !digitsValue.MatchString(value) || n > maxSendEmailBody {
							return fail("invalid SendEmail bodysize")
						}
						probe.SendEmail.BodySize = n
					}
					break
				}
				if subsection == "WebProxyFilter" {
					switch key {
					case "deny_re", "min_interval", "useragent", "maxsize":
						values := make(map[string]string)
						if probe.WebProxyFilter.DenyREText != "" {
							values["deny_re"] = probe.WebProxyFilter.DenyREText
						}
						if probe.WebProxyFilter.MinInterval != time.Second {
							values["min_interval"] = strconv.FormatFloat(probe.WebProxyFilter.MinInterval.Seconds(), 'f', -1, 64)
						}
						if probe.WebProxyFilter.UserAgent != defaultWebProxyFilterUserAgent {
							values["useragent"] = probe.WebProxyFilter.UserAgent
						}
						if probe.WebProxyFilter.MaxSize != 2000 {
							values["maxsize"] = strconv.FormatInt(probe.WebProxyFilter.MaxSize, 10)
						}
						values[key] = value
						options, err := parseWebProxyFilterProbeDefaults(values)
						if err != nil {
							return fail("%v", err)
						}
						probe.WebProxyFilter = options
					case "step", "pings":
						n, err := strconv.Atoi(value)
						if err != nil || !digitsValue.MatchString(value) || n < 1 ||
							(key == "step" && n > math.MaxInt32/2) || (key == "pings" && (n < 3 || n > 1000)) {
							return fail("invalid WebProxyFilter %s", key)
						}
						if key == "step" {
							probe.Step = n
						} else {
							probe.Pings = n
						}
					case "offset":
						if err := validateOffset(value); err != nil {
							return fail("invalid WebProxyFilter offset: %v", err)
						}
						probe.Offset = value
					default:
						return fail("unsupported WebProxyFilter setting %q", key)
					}
					break
				}
				switch key {
				case "binary":
					if subsection == "AnotherDNS" || subsection == "AnotherSSH" || subsection == "SendEmail" {
						return fail("unsupported %s setting %q", subsection, key)
					}
					probe.Binary = value
				case "init_host":
					if subsection != "SSH" || !validSSHInitHost(value) {
						return fail("invalid or unsupported %s init_host", subsection)
					}
					probe.SSHInitHost = value
				case "step", "pings":
					n, err := strconv.Atoi(value)
					if err != nil || !digitsValue.MatchString(value) || n < 1 ||
						(key == "step" && n > math.MaxInt32/2) || (key == "pings" && (n < 3 || n > 1000)) {
						return fail("invalid %s %s", subsection, key)
					}
					if key == "step" {
						probe.Step = n
					} else {
						probe.Pings = n
					}
				case "offset":
					if err := validateOffset(value); err != nil {
						return fail("invalid %s offset: %v", subsection, err)
					}
					probe.Offset = value
				case "game", "port", "timeout", "sourceaddress", "sourceport", "mininterval":
					if subsection != "Qstat" {
						return fail("unsupported %s setting %q", subsection, key)
					}
					switch key {
					case "game":
						probe.Qstat.Game = value
					case "port":
						probe.Qstat.Port = value
					case "timeout":
						probe.Qstat.Timeout = value
					case "sourceaddress":
						probe.Qstat.SourceAddress = value
					case "sourceport":
						probe.Qstat.SourcePort = value
					case "mininterval":
						seconds, err := strconv.ParseFloat(value, 64)
						if err != nil || !secondsValue.MatchString(value) || math.IsInf(seconds, 0) || seconds > 86400 {
							return fail("invalid Qstat mininterval")
						}
						cfg.Warnings = append(cfg.Warnings, "Qstat mininterval is ignored, matching the bundled SmokePing Qstat probe")
					}
				default:
					return fail("unsupported %s setting %q", subsection, key)
				}
				break
			}
			if subsection != "FPing" && subsection != "FPing6" && subsection != "RemoteFPing" && subsection != "NFSping" {
				return fail("unsupported FPing setting %q", key)
			}
			probe := cfg.Probes[subsection]
			if subsection == "NFSping" {
				switch key {
				case "binary", "step", "pings", "offset", "mininterval", "hostinterval", "timeout", "blazemode", "tcp":
				default:
					return fail("unsupported NFSping setting %q", key)
				}
			}
			if subsection == "RemoteFPing" {
				switch key {
				case "rbinary", "rhost", "ruser", "rport", "binary", "step", "pings", "offset", "mininterval", "hostinterval", "timeout", "process_timeout", "packetsize", "protocol", "blazemode":
				default:
					return fail("unsupported RemoteFPing setting %q", key)
				}
			}
			switch key {
			case "binary":
				probe.Binary = value
			case "offset":
				if err := validateOffset(value); err != nil {
					return fail("invalid %s offset: %v", subsection, err)
				}
				probe.Offset = value
			case "rbinary", "rhost", "ruser", "rport":
				if subsection != "RemoteFPing" {
					return fail("unsupported FPing setting %q", key)
				}
				switch key {
				case "rbinary":
					if !remoteArgument.MatchString(value) || strings.HasPrefix(value, "-") {
						return fail("invalid RemoteFPing rbinary")
					}
					probe.RemoteBinary = value
				case "rhost":
					if !remoteArgument.MatchString(value) || strings.HasPrefix(value, "-") || strings.Contains(value, "/") {
						return fail("invalid RemoteFPing rhost")
					}
					probe.RemoteHost = value
				case "ruser":
					if !safeName.MatchString(value) || strings.HasPrefix(value, "-") {
						return fail("invalid RemoteFPing ruser")
					}
					probe.RemoteUser = value
				case "rport":
					port, err := strconv.Atoi(value)
					if err != nil || !digitsValue.MatchString(value) || port < 1 || port > 65535 {
						return fail("invalid RemoteFPing rport")
					}
					probe.RemotePort = port
				}
			case "protocol":
				if value != "4" && value != "6" {
					return fail("invalid FPing protocol")
				}
				probe.Protocol = value
			case "sourceaddress":
				ip := net.ParseIP(value)
				if ip == nil || (subsection == "FPing" && (ip.To4() == nil || strings.Contains(value, ":"))) {
					return fail("invalid FPing sourceaddress")
				}
				probe.SourceAddress = value
			case "interface":
				if strings.ContainsAny(value, " \t\r\n") {
					return fail("invalid FPing interface")
				}
				probe.Interface = value
			case "tos", "fwmark":
				base := 10
				text := value
				if strings.HasPrefix(text, "0x") {
					base, text = 16, text[2:]
				}
				parsed, err := strconv.ParseUint(text, base, 32)
				if err != nil || (key == "tos" && parsed > 255) || (key == "fwmark" && parsed == 0) {
					return fail("invalid FPing %s", key)
				}
				if key == "tos" {
					probe.TOS = value
				} else {
					probe.FWMark = value
				}
			case "blazemode":
				if value != "true" && value != "false" {
					return fail("invalid FPing blazemode")
				}
				probe.BlazeMode = value == "true"
			case "tcp":
				if subsection != "NFSping" || (value != "true" && value != "false") {
					return fail("invalid NFSping tcp")
				}
				probe.NFSTCP = value == "true"
			case "usestdout":
				if value != "true" && value != "false" {
					return fail("invalid FPing usestdout")
				}
				probe.UseStdout = value == "true"
			case "step", "pings":
				n, err := strconv.Atoi(value)
				if err != nil || !digitsValue.MatchString(value) || n <= 0 ||
					(key == "step" && n > math.MaxInt32/2) || (key == "pings" && (n < 3 || n > 1000)) {
					return fail("invalid FPing %s", key)
				}
				if key == "step" {
					probe.Step = n
				} else {
					probe.Pings = n
				}
			case "mininterval", "hostinterval", "timeout":
				seconds, err := strconv.ParseFloat(value, 64)
				if !secondsValue.MatchString(value) || err != nil || math.IsInf(seconds, 0) || seconds*1000 > math.MaxInt32 {
					return fail("invalid FPing %s", key)
				}
				millis := int(seconds * 1000)
				switch key {
				case "mininterval":
					probe.MinIntervalMillis = millis
				case "hostinterval":
					if value != "0" {
						probe.HostIntervalMillis = &millis
					}
				case "timeout":
					if value != "0" {
						probe.TimeoutMillis = &millis
					}
				}
			case "process_timeout":
				duration, err := time.ParseDuration(value + "s")
				if !secondsValue.MatchString(value) || err != nil || duration <= 0 {
					return fail("invalid FPing process_timeout")
				}
				probe.ProcessTimeout = duration
			case "packetsize":
				size, err := strconv.Atoi(value)
				if err != nil || size < 12 || size > 64000 || !digitsValue.MatchString(value) {
					return fail("invalid FPing packetsize")
				}
				probe.PacketSize = size
			default:
				return fail("unsupported FPing setting %q", key)
			}
		case "Targets":
			n := stack[len(stack)-1]
			switch key {
			case "probe":
				if value != "FPing" && value != "FPing6" && value != "RemoteFPing" && value != "NFSping" && value != "DNS" && value != "AnotherDNS" && value != "AnotherSSH" && value != "SSH" && !IsEchoPing(value) && value != "Curl" && value != "AnotherCurl" && value != "TCPPing" && value != "TraceroutePing" && value != "Qstat" && value != "IRTT" && value != "SipSak" && value != "WebProxyFilter" && value != "SendEmail" {
					return fail("unsupported probe %q", value)
				}
				n.probe = value
			case "desthost", "minttl", "maxttl", "wait":
				switch key {
				case "desthost":
					if strings.ContainsAny(value, " \t\r\n/") || strings.HasPrefix(value, "-") {
						return fail("invalid TraceroutePing desthost")
					}
					n.traceDestHost = value
				default:
					if !secondsValue.MatchString(value) {
						return fail("invalid TraceroutePing %s", key)
					}
					if key == "minttl" {
						n.traceMinTTL = value
					} else if key == "maxttl" {
						n.traceMaxTTL = value
					} else {
						n.traceWait = value
					}
				}
			case "host":
				if n == root {
					return fail("unsupported target host %q", value)
				}
				if strings.HasPrefix(value, "/") {
					references, err := parseTargetReferences(value)
					if err != nil {
						return fail("invalid multihost target: %v", err)
					}
					n.references = references
					n.host = value
					break
				}
				if strings.ContainsAny(value, " \t") || strings.HasPrefix(value, "-") {
					return fail("unsupported target host %q", value)
				}
				if strings.HasPrefix(value, "DYNAMIC") {
					hash, ok := strings.CutPrefix(value, "DYNAMIC/")
					decoded, decodeErr := base64.RawStdEncoding.DecodeString(hash)
					if !ok || decodeErr != nil || len(decoded) != 16 || base64.RawStdEncoding.EncodeToString(decoded) != hash {
						return fail("dynamic target host must be DYNAMIC/<SmokePing MD5-base64 secret hash>")
					}
					n.dynamicSecretHash = hash
				} else if strings.Contains(value, "/") {
					return fail("unsupported target host %q", value)
				}
				n.host = value
				if n.dynamicSecretHash != "" {
					n.host = "DYNAMIC"
				}
			case "menu":
				n.menu = value
			case "title":
				n.title = value
			case "remark":
				n.remark = value
			case "rawlog":
				if _, err := rawLogSuffix(value, time.Time{}); err != nil {
					return fail("invalid rawlog: %v", err)
				}
				n.rawLog = value
			case "alerts":
				n.alerts = value
			case "slaves":
				names := strings.Fields(value)
				if len(names) > 64 {
					return fail("slaves supports at most 64 sender names")
				}
				seen := make(map[string]bool, len(names))
				for _, name := range names {
					if !safeName.MatchString(name) || seen[name] {
						return fail("invalid or duplicate sender name %q", name)
					}
					seen[name] = true
				}
				n.slaves = value
				cfg.HasSlaveAssignments = true
			case "nomasterpoll":
				if value != "yes" && value != "no" {
					return fail("nomasterpoll must be yes or no")
				}
				n.noMasterPoll = value
			case "hide":
				if n == root || (value != "yes" && value != "no") {
					return fail("hide must be yes or no in a target section")
				}
				n.hide = value
			case "parents":
				if n == root || len(value) > 4096 {
					return fail("invalid target parents")
				}
				n.parents = value
			case "certificate_watch", "certificate_port", "certificate_timeout", "certificate_warn_days", "certificate_interval":
				if n.certificateWatch == nil {
					n.certificateWatch = make(map[string]string)
				}
				n.certificateWatch[key] = value
			case "alertee":
				n.alertee = value
			case "lookup", "server":
				if strings.ContainsAny(value, " \t\r\n/") || strings.HasPrefix(value, "-") || strings.HasPrefix(value, "+") || strings.HasPrefix(value, "@") {
					return fail("invalid DNS %s", key)
				}
				if key == "lookup" {
					n.lookup = value
				} else {
					n.server = value
				}
			case "port":
				port, err := strconv.Atoi(value)
				if err != nil || !digitsValue.MatchString(value) || port > 65535 {
					return fail("invalid target port")
				}
				n.port = value
			case "pings":
				count, err := strconv.Atoi(value)
				if err != nil || !digitsValue.MatchString(value) || count < 3 || count > 1000 {
					return fail("target pings must be between 3 and 1000")
				}
				n.pings = count
			case "user", "keep_second", "sipsak_timeout":
				if n.sipSak == nil {
					n.sipSak = make(map[string]string)
				}
				n.sipSak[key] = value
			case "urlformat", "timeout", "agent", "interface", "expect", "insecure_ssl", "follow_redirects", "include_redirects", "require_zero_status", "fail_on_http_error", "write_out":
				if n.curl == nil {
					n.curl = make(map[string]string)
				}
				n.curl[key] = value
			case "deny_re", "more_hosts":
				if n.webProxyFilter == nil {
					n.webProxyFilter = make(map[string]string)
				}
				n.webProxyFilter[key] = value
			case "mininterval", "authoritative", "require_noerror", "require_answers", "recordtype", "require_nxdomain", "protocol", "ipversion", "transport", "endpoint", "tls_server_name":
				if n.anotherDNS == nil {
					n.anotherDNS = make(map[string]string)
				}
				n.anotherDNS[key] = value
			case "greeting", "interval":
				if n.anotherSSH == nil {
					n.anotherSSH = make(map[string]string)
				}
				n.anotherSSH[key] = value
			case "metric", "dscp", "length", "localaddr", "serverfill":
				if n.irtt == nil {
					n.irtt = make(map[string]string)
				}
				n.irtt[key] = value
			case "keytype", "ssh_af":
				if n.ssh == nil {
					n.ssh = make(map[string]string)
				}
				n.ssh[key] = value
			case "waittime", "size", "udp", "fill", "priority", "tos", "url", "ignore_cache", "revalidate_data", "accept_redirects", "plugin", "dns_request", "dns_type", "dns_tcp", "ldap_request", "ldap_base", "ldap_scope", "whois_request":
				if n.echoPing == nil {
					n.echoPing = make(map[string]string)
				}
				n.echoPing[key] = value
			default:
				return fail("unsupported Targets setting %q", key)
			}
		case "Alerts":
			if subsection == "" {
				if key != "to" && key != "from" && key != "edgetrigger" {
					return fail("unsupported Alerts setting %q", key)
				}
				alertGlobals[key] = value
			} else {
				if key != "type" && key != "pattern" && key != "comment" && key != "to" && key != "edgetrigger" && key != "priority" {
					return fail("unsupported alert setting %q", key)
				}
				alerts[subsection].values[key] = value
			}
		default:
			return fail("assignment outside a supported section")
		}
	}
	if overviewSeen && (cfg.OverviewWidth == 0 || cfg.OverviewHeight == 0) {
		return Config{}, errors.New("Presentation overview requires width and height")
	}
	if detailSeen && (cfg.DetailWidth == 0 || cfg.DetailHeight == 0 || len(cfg.DetailRanges) == 0) {
		return Config{}, errors.New("Presentation detail requires width, height and at least one graph row")
	}
	if lossColorsSeen && len(cfg.DetailLossColors) == 0 {
		return Config{}, errors.New("Presentation detail loss_colors requires at least one row")
	}
	if uptimeColorsSeen && len(cfg.DetailUptimeColors) == 0 {
		return Config{}, errors.New("Presentation detail uptime_colors requires at least one row")
	}
	if !sections["General"] || !sections["Database"] || !sections["Probes"] || !sections["Targets"] ||
		cfg.DataDir == "" || !filepath.IsAbs(cfg.DataDir) || len(cfg.Probes) == 0 ||
		cfg.Step < 1 || cfg.Step > math.MaxInt32/2 || cfg.Pings < 1 || cfg.Pings > 1000 || len(cfg.Archives) == 0 {
		return Config{}, errors.New("SmokePing config requires General.datadir (absolute), Database step/pings/archives, a supported probe binary and Targets")
	}
	if cfg.DynamicDir == "" {
		cfg.DynamicDir = cfg.DataDir
	}
	if cfg.SyslogFacility != "" || cfg.SyslogPriority != "" {
		facility := cfg.SyslogFacility
		if facility == "" {
			facility = "user"
		}
		if _, err := logging.NativeSyslogConfig(facility, cfg.SyslogPriority); err != nil {
			return Config{}, fmt.Errorf("invalid General syslog settings: %w", err)
		}
		if cfg.SyslogFacility == "" {
			cfg.Warnings = append(cfg.Warnings, "SmokePing General.syslogpriority is not used without syslogfacility")
		}
	}
	if chartsSeen {
		if len(cfg.Charts) == 0 || cfg.ChartsMenu == "" || cfg.ChartsTitle == "" {
			return Config{}, errors.New("Presentation charts requires menu, title and at least one sorter")
		}
		for _, chart := range cfg.Charts {
			if chart.Sorter == "" || chart.Menu == "" || chart.Title == "" {
				return Config{}, fmt.Errorf("Presentation chart %q requires menu, title and sorter", chart.Name)
			}
		}
	}
	if (cfg.MailUser == "") != (cfg.MailPass == "") || (cfg.MailUser != "" && len(cfg.MailHosts) == 0) ||
		strings.ContainsAny(cfg.MailUser+cfg.MailPass, "\x00\r\n") {
		return Config{}, errors.New("SMTP authentication requires mailhost, mailuser and mailpass without control characters")
	}
	for name, probe := range cfg.Probes {
		if name != "DNS" && name != "AnotherDNS" && name != "AnotherSSH" && name != "WebProxyFilter" && name != "SendEmail" && probe.Binary == "" {
			return Config{}, fmt.Errorf("probe %q requires a binary", name)
		}
		if name == "SendEmail" {
			if err := probe.SendEmail.validate(); err != nil {
				return Config{}, err
			}
		}
		if name == "RemoteFPing" && (probe.RemoteHost == "" || probe.RemoteBinary == "") {
			return Config{}, errors.New("RemoteFPing requires rhost and rbinary")
		}
		if name == "Qstat" {
			if err := probe.Qstat.validate(); err != nil {
				return Config{}, err
			}
		}
	}
	if sections["Alerts"] {
		if len(alerts) == 0 || (cfg.AlertWebhookFile == "" && (alertGlobals["to"] == "" || alertGlobals["from"] == "")) {
			return Config{}, errors.New("Alerts requires to, from and at least one detector")
		}
		if edge := alertGlobals["edgetrigger"]; edge != "" && edge != "yes" && edge != "no" {
			return Config{}, errors.New("invalid Alerts.edgetrigger")
		}
		if alertGlobals["from"] != "" && !validEmail(alertGlobals["from"]) {
			return Config{}, errors.New("invalid Alerts.from email address")
		}
		cfg.AlertFrom = alertGlobals["from"]
		if alertGlobals["to"] != "" {
			rootRecipients, err := alertRecipients(alertGlobals["to"])
			if err != nil {
				return Config{}, fmt.Errorf("Alerts.to: %w", err)
			}
			cfg.AlertRecipients = rootRecipients
		}
		cfg.Alerts = make(map[string]Alert, len(alerts))
		for name, definition := range alerts {
			values := definition.values
			if values["type"] == "" || values["pattern"] == "" || values["comment"] == "" {
				return Config{}, fmt.Errorf("alert %q requires type, pattern and comment", name)
			}
			var pattern Pattern
			var matcher *Matcher
			var err error
			if values["type"] == "matcher" {
				matcher, err = CompileMatcher(values["pattern"])
			} else {
				pattern, err = CompilePattern(values["type"], values["pattern"])
			}
			if err != nil {
				return Config{}, fmt.Errorf("alert %q: %w", name, err)
			}
			edge := values["edgetrigger"]
			if edge == "" {
				edge = alertGlobals["edgetrigger"]
			}
			if edge != "" && edge != "yes" && edge != "no" {
				return Config{}, fmt.Errorf("alert %q: invalid edgetrigger", name)
			}
			priority := 0
			if values["priority"] != "" {
				priority, err = strconv.Atoi(values["priority"])
				if err != nil || !digitsValue.MatchString(values["priority"]) || priority < 1 || priority > math.MaxInt32 {
					return Config{}, fmt.Errorf("alert %q: invalid priority", name)
				}
			}
			var recipients []AlertRecipient
			if values["to"] != "" {
				more, err := alertRecipients(values["to"])
				if err != nil {
					return Config{}, fmt.Errorf("alert %q to: %w", name, err)
				}
				recipients = append(recipients, more...)
			}
			cfg.Alerts[name] = Alert{Name: name, Type: values["type"], Comment: values["comment"], PatternText: values["pattern"], Pattern: pattern, Matcher: matcher, Recipients: recipients, EdgeTrigger: edge == "yes", Priority: priority}
		}
	}
	if sections["Slaves"] {
		if cfg.SlaveSecrets == "" || len(cfg.Slaves) == 0 {
			return Config{}, errors.New("Slaves requires secrets and at least one sender")
		}
		for name, slave := range cfg.Slaves {
			if slave.DisplayName == "" || slave.Color == "" {
				return Config{}, fmt.Errorf("sender %q requires display_name and color", name)
			}
			for probeName := range slave.BinaryOverrides {
				probe := cfg.Probes[probeName]
				if probe == nil || probeName == "AnotherDNS" || probeName == "AnotherSSH" || probeName == "WebProxyFilter" || probeName == "SendEmail" {
					return Config{}, fmt.Errorf("sender %q override references unknown or unsupported binary probe %q", name, probeName)
				}
			}
			for probeName := range slave.ProbeOffsetOverrides {
				if cfg.Probes[probeName] == nil {
					return Config{}, fmt.Errorf("sender %q offset override references unknown probe %q", name, probeName)
				}
			}
			for probeName := range slave.ProbeStepOverrides {
				if cfg.Probes[probeName] == nil {
					return Config{}, fmt.Errorf("sender %q step override references unknown probe %q", name, probeName)
				}
			}
		}
		cfg.HasSlaveAssignments = true
	}
	cfg.TargetTitle = root.title
	if cfg.TargetTitle == "" {
		cfg.TargetTitle = root.menu
	}
	cfg.TargetRemark = root.remark
	for _, n := range nodes {
		label := n.menu
		if label == "" {
			label = n.title
		}
		if label == "" {
			label = n.host
		}
		if label == "" {
			label = filepath.Base(n.path)
		}
		hidden := false
		for current := n; current != nil; current = current.parent {
			hidden = hidden || current.hide == "yes"
		}
		cfg.TargetNodes = append(cfg.TargetNodes, TargetNode{Path: n.path, Label: label, Title: n.title, Remark: n.remark, Measured: n.host != "", Hidden: hidden})
		if n.host == "" {
			continue
		}
		if len(n.references) != 0 {
			for key := range n.keys {
				if key != "host" && key != "menu" && key != "title" && key != "remark" && key != "hide" && key != "parents" {
					return Config{}, fmt.Errorf("multihost target %q cannot have measurement setting %q", n.path, key)
				}
			}
			cfg.Comparisons = append(cfg.Comparisons, ComparisonTarget{Path: n.path, Label: label, Title: n.title, Remark: n.remark, References: n.references})
			continue
		}
		probe := ""
		for current := n; current != nil; current = current.parent {
			if current.probe != "" {
				probe = current.probe
				break
			}
		}
		if probe == "" || cfg.Probes[probe] == nil {
			return Config{}, fmt.Errorf("target %q has no matching inherited supported probe", n.path)
		}
		if n.dynamicSecretHash != "" && probe != "FPing" && probe != "FPing6" && probe != "RemoteFPing" {
			return Config{}, fmt.Errorf("target %q: dynamic addresses are supported only for FPing, FPing6 and RemoteFPing", n.path)
		}
		if probe == "RemoteFPing" && n.dynamicSecretHash == "" && (!remoteArgument.MatchString(n.host) || strings.Contains(n.host, "/")) {
			return Config{}, fmt.Errorf("target %q: unsafe RemoteFPing host", n.path)
		}
		traceValues := make(map[string]string)
		for current := n; current != nil; current = current.parent {
			for key, value := range map[string]string{
				"desthost": current.traceDestHost, "minttl": current.traceMinTTL,
				"maxttl": current.traceMaxTTL, "wait": current.traceWait,
			} {
				if value != "" {
					if _, exists := traceValues[key]; !exists {
						traceValues[key] = value
					}
				}
			}
		}
		var traceDestHost string
		traceMinTTL, traceMaxTTL, traceWait := 0, 0, 0.0
		if probe == "TraceroutePing" {
			traceMinTTL, traceMaxTTL, traceWait = 1, 30, 1.0
			hostIP := net.ParseIP(n.host)
			destIP := net.ParseIP(traceValues["desthost"])
			if hostIP == nil || hostIP.To4() == nil || destIP == nil || destIP.To4() == nil {
				return Config{}, fmt.Errorf("target %q: TraceroutePing requires numeric IPv4 host and desthost", n.path)
			}
			traceDestHost = destIP.To4().String()
			n.host = hostIP.To4().String()
			for key, dest := range map[string]*int{"minttl": &traceMinTTL, "maxttl": &traceMaxTTL} {
				if value := traceValues[key]; value != "" {
					parsed, err := strconv.Atoi(value)
					if err != nil || !digitsValue.MatchString(value) || parsed < 1 || parsed > 255 {
						return Config{}, fmt.Errorf("target %q: TraceroutePing %s must be between 1 and 255", n.path, key)
					}
					*dest = parsed
				}
			}
			if value := traceValues["wait"]; value != "" {
				parsed, err := strconv.ParseFloat(value, 64)
				if err != nil || parsed <= 0 || parsed > 60 || math.IsInf(parsed, 0) || math.IsNaN(parsed) {
					return Config{}, fmt.Errorf("target %q: TraceroutePing wait must be greater than 0 and at most 60 seconds", n.path)
				}
				traceWait = parsed
			}
			if traceMinTTL > traceMaxTTL {
				return Config{}, fmt.Errorf("target %q: TraceroutePing minttl exceeds maxttl", n.path)
			}
		} else if len(traceValues) != 0 {
			return Config{}, fmt.Errorf("target %q has TraceroutePing settings but uses probe %s", n.path, probe)
		}
		var lookup, server string
		for current := n; current != nil; current = current.parent {
			if lookup == "" {
				lookup = current.lookup
			}
			if server == "" {
				server = current.server
			}
		}
		serverConfigured := server != ""
		if probe != "DNS" && probe != "AnotherDNS" && (lookup != "" || server != "") {
			return Config{}, fmt.Errorf("target %q has DNS settings but uses probe %s", n.path, probe)
		}
		if probe == "AnotherDNS" && server != "" {
			return Config{}, fmt.Errorf("target %q: AnotherDNS does not support server", n.path)
		}
		if probe == "DNS" {
			if lookup == "" {
				lookup = n.host
			}
			if server == "" {
				server = n.host
			}
			if strings.ContainsAny(lookup+server, " \t\r\n/") || strings.HasPrefix(lookup, "-") || strings.HasPrefix(lookup, "+") || strings.HasPrefix(lookup, "@") || strings.HasPrefix(server, "-") || strings.HasPrefix(server, "+") || strings.HasPrefix(server, "@") {
				return Config{}, fmt.Errorf("target %q has invalid DNS lookup or server", n.path)
			}
		}
		curlValues := make(map[string]string)
		for current := n; current != nil; current = current.parent {
			for key, value := range current.curl {
				if _, exists := curlValues[key]; !exists {
					curlValues[key] = value
				}
			}
		}
		var curl CurlOptions
		var dnsTimeout time.Duration
		if probe == "DNS" {
			dnsTimeout = digAttemptTimeout
			if timeout, exists := curlValues["timeout"]; exists {
				var err error
				dnsTimeout, err = parseDNSTimeout(timeout)
				if err != nil {
					return Config{}, fmt.Errorf("target %q: %w", n.path, err)
				}
				delete(curlValues, "timeout")
			}
		}
		webProxyValues := make(map[string]string)
		for current := n; current != nil; current = current.parent {
			for key, value := range current.webProxyFilter {
				if _, exists := webProxyValues[key]; !exists {
					webProxyValues[key] = value
				}
			}
		}
		var webProxyFilter WebProxyFilterOptions
		if probe == "WebProxyFilter" {
			if timeout, exists := curlValues["timeout"]; exists {
				webProxyValues["timeout"] = timeout
				delete(curlValues, "timeout")
			}
			if _, err := webProxyFilterURL(n.host); err != nil {
				return Config{}, fmt.Errorf("target %q: %w", n.path, err)
			}
			var err error
			webProxyFilter, err = parseWebProxyFilterTargetOptions(cfg.Probes[probe].WebProxyFilter, webProxyValues)
			if err != nil {
				return Config{}, fmt.Errorf("target %q: %w", n.path, err)
			}
			for _, host := range webProxyFilter.MoreHosts {
				if _, err := webProxyFilterURL(host); err != nil {
					return Config{}, fmt.Errorf("target %q: %w", n.path, err)
				}
			}
		} else if len(webProxyValues) != 0 {
			return Config{}, fmt.Errorf("target %q has WebProxyFilter settings but uses probe %s", n.path, probe)
		}
		var anotherDNS AnotherDNSOptions
		var anotherSSH AnotherSSHOptions
		var ssh SSHOptions
		var echoPing EchoPingOptions
		var irtt IRTTOptions
		var sipSak SipSakOptions
		sipValues := make(map[string]string)
		dnsValues := make(map[string]string)
		sshValues := make(map[string]string)
		keyscanValues := make(map[string]string)
		echoValues := make(map[string]string)
		irttValues := make(map[string]string)
		for current := n; current != nil; current = current.parent {
			for key, value := range current.sipSak {
				if _, exists := sipValues[key]; !exists {
					sipValues[key] = value
				}
			}
			for key, value := range current.anotherDNS {
				if _, exists := dnsValues[key]; !exists {
					dnsValues[key] = value
				}
			}
			for key, value := range current.anotherSSH {
				if _, exists := sshValues[key]; !exists {
					sshValues[key] = value
				}
			}
			for key, value := range current.ssh {
				if _, exists := keyscanValues[key]; !exists {
					keyscanValues[key] = value
				}
			}
			for key, value := range current.echoPing {
				if _, exists := echoValues[key]; !exists {
					echoValues[key] = value
				}
			}
			for key, value := range current.irtt {
				if _, exists := irttValues[key]; !exists {
					irttValues[key] = value
				}
			}
		}
		if probe == "SipSak" {
			var err error
			sipSak, err = parseSipSakOptions(sipValues, n.host)
			if err != nil {
				return Config{}, fmt.Errorf("target %q: %w", n.path, err)
			}
		} else if len(sipValues) != 0 {
			return Config{}, fmt.Errorf("target %q has SipSak settings but uses probe %s", n.path, probe)
		}
		if probe == "IRTT" {
			if interval, exists := sshValues["interval"]; exists {
				irttValues["interval"] = interval
				delete(sshValues, "interval")
			}
			if version, exists := dnsValues["ipversion"]; exists {
				irttValues["ipversion"] = version
				delete(dnsValues, "ipversion")
			}
			if fill, exists := echoValues["fill"]; exists {
				irttValues["fill"] = fill
				delete(echoValues, "fill")
			}
			var err error
			irtt, err = parseIRTTOptions(irttValues)
			if err != nil {
				return Config{}, fmt.Errorf("target %q: %w", n.path, err)
			}
		} else if len(irttValues) != 0 {
			return Config{}, fmt.Errorf("target %q has IRTT settings but uses probe %s", n.path, probe)
		}
		if IsEchoPing(probe) {
			if version, exists := dnsValues["ipversion"]; exists {
				echoValues["ipversion"] = version
				delete(dnsValues, "ipversion")
			}
			if timeout, exists := curlValues["timeout"]; exists {
				echoValues["timeout"] = timeout
				delete(curlValues, "timeout")
			}
			var err error
			echoPing, err = parseEchoPingOptions(echoValues, probe)
			if err != nil {
				return Config{}, fmt.Errorf("target %q: %w", n.path, err)
			}
		} else if len(echoValues) != 0 {
			return Config{}, fmt.Errorf("target %q has EchoPing settings but uses probe %s", n.path, probe)
		}
		if probe == "AnotherSSH" {
			if interval, exists := dnsValues["mininterval"]; exists {
				sshValues["mininterval"] = interval
				delete(dnsValues, "mininterval")
			}
			if timeout, exists := curlValues["timeout"]; exists {
				sshValues["timeout"] = timeout
				delete(curlValues, "timeout")
			}
			var err error
			anotherSSH, err = parseAnotherSSHOptions(sshValues)
			if err != nil {
				return Config{}, fmt.Errorf("target %q: %w", n.path, err)
			}
		} else if len(sshValues) != 0 {
			return Config{}, fmt.Errorf("target %q has AnotherSSH settings but uses probe %s", n.path, probe)
		}
		if probe == "SSH" {
			var err error
			ssh, err = parseSSHOptions(keyscanValues)
			if err != nil {
				return Config{}, fmt.Errorf("target %q: %w", n.path, err)
			}
		} else if len(keyscanValues) != 0 {
			return Config{}, fmt.Errorf("target %q has SSH settings but uses probe %s", n.path, probe)
		}
		dnsRequireNoError, dnsRequireAnswers := false, 0
		dnsTransport, dnsEndpoint, dnsRecordType, dnsTLSServerName := "", "", "", ""
		if probe == "DNS" {
			if value, exists := dnsValues["require_noerror"]; exists {
				if value != "0" && value != "1" {
					return Config{}, fmt.Errorf("target %q: invalid DNS require_noerror", n.path)
				}
				dnsRequireNoError = value == "1"
				delete(dnsValues, "require_noerror")
			}
			if value, exists := dnsValues["require_answers"]; exists {
				count, err := strconv.Atoi(value)
				if err != nil || !digitsValue.MatchString(value) || count > 65535 {
					return Config{}, fmt.Errorf("target %q: invalid DNS require_answers", n.path)
				}
				dnsRequireAnswers = count
				delete(dnsValues, "require_answers")
			}
			dnsTransport = dnsValues["transport"]
			dnsEndpoint = dnsValues["endpoint"]
			dnsRecordType = dnsValues["recordtype"]
			dnsTLSServerName = dnsValues["tls_server_name"]
			delete(dnsValues, "transport")
			delete(dnsValues, "endpoint")
			delete(dnsValues, "recordtype")
			delete(dnsValues, "tls_server_name")
			if dnsTransport != "" && dnsTransport != "dot" && dnsTransport != "doh" {
				return Config{}, fmt.Errorf("target %q: DNS transport must be dot or doh", n.path)
			}
			if dnsTransport == "" && (dnsEndpoint != "" || dnsRecordType != "" || dnsTLSServerName != "") {
				return Config{}, fmt.Errorf("target %q: DNS endpoint and recordtype require an encrypted DNS transport", n.path)
			}
			if dnsTransport != "dot" && dnsTLSServerName != "" {
				return Config{}, fmt.Errorf("target %q: tls_server_name is only supported for DNS-over-TLS", n.path)
			}
			if dnsTransport == "dot" {
				if dnsEndpoint != "" || !serverConfigured {
					return Config{}, fmt.Errorf("target %q: DNS-over-TLS requires server and does not use endpoint", n.path)
				}
			} else if dnsTransport == "doh" {
				if dnsEndpoint == "" || serverConfigured {
					return Config{}, fmt.Errorf("target %q: DNS-over-HTTPS requires endpoint and does not use server or port", n.path)
				}
				server = ""
			}
		}
		if probe == "AnotherDNS" {
			if timeout, exists := curlValues["timeout"]; exists {
				dnsValues["timeout"] = timeout
				delete(curlValues, "timeout")
			}
			if lookup == "" {
				lookup = n.host
			}
			var err error
			anotherDNS, err = parseAnotherDNSOptions(dnsValues, lookup)
			if err != nil {
				return Config{}, fmt.Errorf("target %q: %w", n.path, err)
			}
		} else if len(dnsValues) != 0 {
			return Config{}, fmt.Errorf("target %q has AnotherDNS settings but uses probe %s", n.path, probe)
		}
		if probe == "Curl" || probe == "AnotherCurl" {
			var err error
			curl, err = parseCurlOptions(curlValues, n.host, probe == "AnotherCurl")
			if err != nil {
				return Config{}, fmt.Errorf("target %q: %w", n.path, err)
			}
		} else if len(curlValues) > 0 {
			return Config{}, fmt.Errorf("target %q has Curl settings but uses probe %s", n.path, probe)
		}
		port := 0
		portSet := false
		for current := n; current != nil; current = current.parent {
			if current.port != "" {
				if probe != "TCPPing" && probe != "AnotherDNS" && probe != "AnotherSSH" && probe != "SSH" && probe != "EchoPingHttp" && probe != "EchoPingHttps" && probe != "SipSak" && probe != "SendEmail" && !(probe == "DNS" && dnsTransport == "dot") {
					return Config{}, fmt.Errorf("target %q has port but uses probe %s", n.path, probe)
				}
				port, _ = strconv.Atoi(current.port)
				portSet = true
				break
			}
		}
		if probe == "SendEmail" {
			if portSet && port == 0 {
				return Config{}, fmt.Errorf("target %q: SendEmail port must be nonzero", n.path)
			}
			if !portSet {
				port = 25
			}
			if err := validateSendEmailHost(n.host); err != nil {
				return Config{}, fmt.Errorf("target %q: %w", n.path, err)
			}
		}
		if probe == "DNS" && dnsTransport == "doh" && portSet {
			return Config{}, fmt.Errorf("target %q: DNS-over-HTTPS endpoint already specifies its port", n.path)
		}
		if probe == "SipSak" {
			if portSet && port == 0 {
				return Config{}, fmt.Errorf("target %q: SipSak port must be nonzero", n.path)
			}
			sipSak.Port = port
		}
		if probe == "AnotherDNS" {
			if portSet && port == 0 {
				return Config{}, fmt.Errorf("target %q: AnotherDNS port must be nonzero", n.path)
			}
			if !portSet {
				port = 53
			}
			anotherDNS.Port = port
		}
		if probe == "AnotherSSH" {
			if portSet && port == 0 {
				return Config{}, fmt.Errorf("target %q: AnotherSSH port must be nonzero", n.path)
			}
			if !portSet {
				port = 22
			}
			anotherSSH.Port = port
		}
		if probe == "SSH" {
			if portSet && port == 0 {
				return Config{}, fmt.Errorf("target %q: SSH port must be nonzero", n.path)
			}
			if !portSet {
				port = 22
			}
			ssh.Port = port
		}
		if (probe == "EchoPingHttp" || probe == "EchoPingHttps") && portSet {
			echoPing.Port = strconv.Itoa(port)
		}
		pings := 0
		for current := n; current != nil; current = current.parent {
			if current.pings != 0 {
				if probe == "FPing" || probe == "FPing6" || probe == "RemoteFPing" || probe == "NFSping" {
					return Config{}, fmt.Errorf("target %q: pings is unsupported for %s", n.path, probe)
				}
				pings = current.pings
				break
			}
		}
		if probe == "WebProxyFilter" {
			effectivePings := cfg.Pings
			if cfg.Probes[probe].Pings != 0 {
				effectivePings = cfg.Probes[probe].Pings
			}
			if pings != 0 {
				effectivePings = pings
			}
			if len(webProxyFilter.MoreHosts)+1 > effectivePings {
				return Config{}, fmt.Errorf("target %q has more WebProxyFilter hosts than available pings", n.path)
			}
		}
		var alertNames []string
		var recipients []AlertRecipient
		var slaves []string
		noMasterPoll := false
		for current := n; current != nil; current = current.parent {
			if current.keys["nomasterpoll"] {
				noMasterPoll = current.noMasterPoll == "yes"
				break
			}
		}
		for current := n; current != nil; current = current.parent {
			if current.keys["slaves"] {
				slaves = strings.Fields(current.slaves)
				break
			}
		}
		if sections["Slaves"] {
			for _, name := range slaves {
				if _, exists := cfg.Slaves[name]; !exists {
					return Config{}, fmt.Errorf("target %q: undefined sender %q", n.path, name)
				}
			}
		}
		for current := n; current != nil; current = current.parent {
			if current.alerts != "" {
				for _, name := range strings.Split(current.alerts, ",") {
					name = strings.TrimSpace(name)
					if _, ok := cfg.Alerts[name]; !ok {
						return Config{}, fmt.Errorf("target %q: undefined alert %q", n.path, name)
					}
					alertNames = append(alertNames, name)
				}
				break
			}
		}
		for current := n; current != nil; current = current.parent {
			if current.alertee != "" {
				var err error
				recipients, err = alertRecipients(current.alertee)
				if err != nil {
					return Config{}, fmt.Errorf("target %q alertee: %w", n.path, err)
				}
				break
			}
		}
		certificateSettings := resolvedCertificateWatchSettings(n)
		certificateWatch, err := parseCertificateWatch(certificateSettings, n.path, n.host, n.dynamicSecretHash != "", len(alertNames) != 0)
		if err != nil {
			return Config{}, fmt.Errorf("target %q: %w", n.path, err)
		}
		if n.dynamicSecretHash != "" {
			if n.rawLog != "" || len(alertNames) != 0 || len(recipients) != 0 || len(slaves) != 0 || noMasterPoll {
				return Config{}, fmt.Errorf("target %q: dynamic addresses do not support raw logs, alerts, sender assignments or nomasterpoll", n.path)
			}
		}
		if probe == "DNS" && dnsTransport == "" && cfg.Probes[probe].Binary == "" {
			return Config{}, fmt.Errorf("target %q: DNS requires a binary unless an encrypted transport is configured", n.path)
		}
		if probe == "DNS" && dnsTransport == "dot" && port == 0 {
			if portSet {
				return Config{}, fmt.Errorf("target %q: DNS-over-TLS port must be nonzero", n.path)
			}
			port = 853
		}
		if probe == "DNS" && dnsTransport != "" {
			if err := validateDNSQuestion(lookup, dnsRecordType); err != nil {
				return Config{}, fmt.Errorf("target %q: %w", n.path, err)
			}
			if err := validateEncryptedDNSOptions(dnsTransport, server, dnsEndpoint, dnsTLSServerName, dnsRecordType, port); err != nil {
				return Config{}, fmt.Errorf("target %q: %w", n.path, err)
			}
		}
		cfg.Targets = append(cfg.Targets, Target{Path: n.path, Host: n.host, Label: label, Probe: probe, Dynamic: n.dynamicSecretHash != "", DynamicSecretHash: n.dynamicSecretHash, CertificateWatch: certificateWatch, RawLog: n.rawLog, TraceDestHost: traceDestHost, TraceMinTTL: traceMinTTL, TraceMaxTTL: traceMaxTTL, TraceWait: traceWait, Lookup: lookup, Server: server, DNSTimeout: dnsTimeout, DNSRequireNoError: dnsRequireNoError, DNSRequireAnswers: dnsRequireAnswers, DNSTransport: dnsTransport, DNSEndpoint: dnsEndpoint, DNSTLSServerName: dnsTLSServerName, DNSRecordType: dnsRecordType, DNSPort: port, Curl: curl, AnotherDNS: anotherDNS, AnotherSSH: anotherSSH, SSH: ssh, EchoPing: echoPing, WebProxyFilter: webProxyFilter, IRTT: irtt, SipSak: sipSak, Port: port, Pings: pings, Alerts: alertNames, Recipients: recipients, Slaves: slaves, NoMasterPoll: noMasterPoll})
	}
	cfg.CertificateWatches = certificateWatchesFromTargets(cfg.Targets)

	if len(cfg.Targets) == 0 {
		return Config{}, errors.New("SmokePing config has no measurable targets")
	}
	if cfg.AlertWebhookFile != "" && !cfg.SenderSilenceAlert {
		hasConsumer := false
		for _, target := range cfg.Targets {
			if len(target.Alerts) != 0 {
				hasConsumer = true
				break
			}
		}
		if !hasConsumer {
			return Config{}, errors.New("General.alert_webhook_file requires configured alert detectors on a target or sender silence alerts")
		}
	}
	if cfg.AlertFrom == "" {
		hasEmail := func(recipients []AlertRecipient) bool {
			for _, recipient := range recipients {
				if recipient.Email != "" {
					return true
				}
			}
			return false
		}
		if hasEmail(cfg.AlertRecipients) {
			return Config{}, errors.New("Alerts.from is required for email recipients")
		}
		for _, alert := range cfg.Alerts {
			if hasEmail(alert.Recipients) {
				return Config{}, errors.New("Alerts.from is required for email recipients")
			}
		}
		for _, target := range cfg.Targets {
			if hasEmail(target.Recipients) {
				return Config{}, errors.New("Alerts.from is required for email recipients")
			}
		}
	}
	if err := validateComparisons(cfg); err != nil {
		return Config{}, err
	}
	if err := buildTargetHierarchies(&cfg, nodes); err != nil {
		return Config{}, err
	}
	hasDynamic := false
	for _, target := range cfg.Targets {
		hasDynamic = hasDynamic || target.Dynamic
	}
	if dynamicDirExplicit && !hasDynamic {
		cfg.Warnings = append(cfg.Warnings, "SmokePing General.dyndir is not used because there are no dynamic targets")
	}
	if hasDynamic && (!filepath.IsAbs(cfg.DynamicDir) || filepath.Clean(cfg.DynamicDir) != cfg.DynamicDir) {
		return Config{}, errors.New("General.dyndir must be an absolute, clean path for dynamic targets")
	}
	return cfg, nil
}

func alertRecipients(value string) ([]AlertRecipient, error) {
	var recipients []AlertRecipient
	for _, recipient := range strings.Split(value, ",") {
		recipient = strings.TrimSpace(recipient)
		if strings.HasPrefix(recipient, "|") {
			if len(recipient) == 1 || strings.ContainsAny(recipient[1:], " \t\r\n") {
				return nil, fmt.Errorf("invalid alert command %q", recipient)
			}
			recipients = append(recipients, AlertRecipient{Command: recipient[1:]})
		} else if validEmail(recipient) {
			recipients = append(recipients, AlertRecipient{Email: recipient})
		} else {
			return nil, fmt.Errorf("unsupported alert recipient %q", recipient)
		}
		if len(recipients) > 100 {
			return nil, errors.New("more than 100 alert recipients are not supported")
		}
	}
	return recipients, nil
}

func validEmail(value string) bool {
	if strings.HasPrefix(value, "-") || strings.ContainsAny(value, " \t\r\n") || !strings.Contains(value, "@") {
		return false
	}
	address, err := mail.ParseAddress(value)
	return err == nil && address.Address == value && address.Name == ""
}
