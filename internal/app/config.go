// Package app contains the Go foreground runtime.
package app

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	commandprobe "github.com/rpinz/ashtray/internal/command"
	"github.com/rpinz/ashtray/internal/extensions"
	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/graphite"
	intervalpkg "github.com/rpinz/ashtray/internal/interval"
	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/logparse"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/web"
	"github.com/rpinz/ashtray/internal/whisper"
	"github.com/rpinz/ashtray/internal/zeromq"
)

// Config contains the subset of Ashtray configuration supported by the Go runtime.
type Config struct {
	RuntimeDir                     string
	PIDFile                        string
	Bind                           string
	DashboardAuthFile              string
	MetricsListen                  string
	MetricsAuthFile                string
	MetricsTLS                     *tls.Config
	Limit                          int
	HistoryLimits                  map[string]int
	DashboardOutput                string
	Layout                         *web.Layout
	layoutReload                   *layoutReloader
	Prometheus                     map[string]int
	Graphite                       map[string]graphite.Output
	ZeroMQ                         map[string]zeromq.Config
	RRD                            map[string]rrd.Config
	SmokeRRD                       map[string]rrd.SmokeConfig
	SmokeAlerts                    map[string]smokeping.AlertOutputConfig
	SmokeRemoteAlerts              map[string]smokeping.AlertOutputConfig
	SmokeSenderStaleAfter          time.Duration
	SmokeSenderSilenceAlert        *smokeping.SenderFreshnessAlertConfig
	SmokeSchedules                 map[string]SmokeSchedule
	SmokeSerialSchedule            *SmokeSchedule
	perlForkBatches                []perlForkBatchConfig
	SmokeRawLogs                   map[string]smokeping.RawLogConfig
	SmokeRemoteRawLogs             map[string]smokeping.RawLogConfig
	SmokeSlave                     *smokeping.SlaveConfig
	SmokeMaster                    *SmokeMasterConfig
	SmokeTargets                   map[string]smokeping.SlaveTarget
	SmokeCertificateWatches        []smokeping.CertificateWatchTarget
	SmokeCertificateWebhooks       []smokeping.AlertWebhookConfig
	SmokeSenderConfigs             map[string]*smokeping.SenderProbeConfig
	SmokeTargetSlaves              map[string][]string
	SmokeDynamicDir                string
	SmokeDynamicTargets            map[string]string
	AllowLegacyDynamicRegistration bool
	SmokeHasSlaveAssignments       bool
	SmokeSlaveSecrets              string
	SmokeNativeSlaves              map[string]smokeping.NativeSlave
	Whisper                        map[string]whisper.Config
	ProbeOutputs                   map[string][]string
	Probes                         []fping.Probe
	SmokeDNSProbes                 []smokeping.DNSProbe
	SmokeSendEmailProbes           []smokeping.SendEmailProbe
	SmokeQstatProbes               []smokeping.QstatProbe
	SmokeSipSakProbes              []smokeping.SipSakProbe
	SmokeIRTTProbes                []smokeping.IRTTProbe
	SmokeNFSProbes                 []smokeping.NFSpingProbe
	SmokeAnotherDNSProbes          []smokeping.AnotherDNSProbe
	SmokeAnotherSSHProbes          []smokeping.AnotherSSHProbe
	SmokeSSHProbes                 []smokeping.SSHProbe
	SmokeEchoPingProbes            []smokeping.EchoPingProbe
	SmokeCurlProbes                []smokeping.CurlProbe
	SmokeWebProxyFilterProbes      []smokeping.WebProxyFilterProbe
	SmokeTCPProbes                 []smokeping.TCPPingProbe
	SmokeTraceroutePingProbes      []smokeping.TraceroutePingProbe
	MTRProbes                      []fping.MTRProbe
	CommandProbes                  []commandprobe.Probe
	PluginPaths                    []string
	CustomProbes                   []extensions.Instance
	CustomOutputs                  map[string]extensions.Instance
	Targets                        []web.Target
	GroupPlots                     []web.GroupPlot
	LegacyGraphs                   map[string]web.GroupPlot
	TargetTree                     []web.TargetNode
	TargetSearchLiteral            bool
	SmokeGraphTextColor            *[3]byte
	SmokeGraphBorderColor          *[3]byte
	SmokeGraphBackgroundColor      *[3]byte
	SmokeGraphNoBorders            bool
	SmokeOverviewRange             string
	SmokeOverviewMaxRTT            float64
	SmokeOverviewMedianColor       *[3]byte
	SmokeMultihostColors           [][3]byte
	SmokeOverviewTimeFormat        string
	SmokeOverviewWidth             int
	SmokeOverviewHeight            int
	SmokeDetailRanges              []web.SmokeHistoryRange
	SmokeDetailWidth               int
	SmokeDetailHeight              int
	SmokeDetailMaxRTT              float64
	SmokeDetailNoDataColor         *[3]byte
	SmokeDetailLossBackground      bool
	SmokeDetailLossColors          []smokeping.DetailLossColor
	SmokeDetailUptimeColors        []smokeping.DetailUptimeColor
	SmokeDetailLogarithmic         bool
	SmokeDetailTimeFormat          string
	SmokeUnisonTolerance           float64
	SmokeCharts                    []web.SmokeChart
	SmokeChartsMenu                string
	SmokeChartsTitle               string
	SmokeComparisons               []web.SmokeComparisonTarget
	SmokeDualStackComparisons      []web.SmokeDualStackComparison
	LogProbes                      []logparse.Config
	Logging                        *logging.Config
	Warnings                       []string
	reloadSource                   []byte
}

// SmokeMasterConfig configures a manually managed protocol-2 receiver.
type SmokeMasterConfig struct {
	Listen             string
	Senders            []SmokeMasterSender
	TLS                *tls.Config
	AllowProtocol2HTTP bool
}

type SmokeMasterSender struct {
	Name, SecretFile, SecretsFile, DisplayName, Color, Location string
}

type SmokeSchedule struct {
	Step, Offset time.Duration
}

// LoadConfig loads config.yml, config.yaml or config.json from a home directory.
func LoadConfig(home string) (Config, error) {
	data, path, err := readConfig(home)
	if err != nil {
		return Config{}, err
	}
	var raw struct {
		Ashtray map[string]any   `yaml:"ashtray"`
		Plugins []map[string]any `yaml:"plugins"`
		Probes  []map[string]any `yaml:"probes"`
		Logging map[string]any   `yaml:"logging"`
	}
	decoder := yaml.NewDecoder(strings.NewReader(string(data)))
	decoder.KnownFields(true)
	if err := decoder.Decode(&raw); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	probeFieldOrders, pluginFieldOrders, err := logFieldOrders(data)
	if err != nil {
		return Config{}, fmt.Errorf("parse %s field order: %w", path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return Config{}, fmt.Errorf("parse %s: %w", path, err)
		}
		return Config{}, fmt.Errorf("parse %s: multiple YAML documents are not supported", path)
	}
	cfg := Config{Limit: 500, HistoryLimits: make(map[string]int), Prometheus: make(map[string]int), Graphite: make(map[string]graphite.Output), ZeroMQ: make(map[string]zeromq.Config), RRD: make(map[string]rrd.Config), SmokeRRD: make(map[string]rrd.SmokeConfig), Whisper: make(map[string]whisper.Config), ProbeOutputs: make(map[string][]string), CustomOutputs: make(map[string]extensions.Instance)}
	cfg.reloadSource = append([]byte(nil), data...)
	if len(raw.Logging) > 0 {
		cfg.Logging, err = logging.Parse(raw.Logging)
		if err != nil {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("unsupported logging configuration; using Go defaults: %v", err))
		}
	}
	for key := range raw.Ashtray {
		if key != "home_dir" && key != "pidfile" && key != "plugin_path" {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("ashtray option %q is not yet supported", key))
		}
	}
	baseDir, err := filepath.Abs(home)
	if err != nil {
		return Config{}, err
	}
	if configured, ok := raw.Ashtray["home_dir"]; ok && configured != nil {
		path, valid := configured.(string)
		if !valid || path == "" {
			return Config{}, errors.New("ashtray home_dir must be a nonempty directory")
		}
		baseDir, err = filepath.Abs(path)
		if err != nil {
			return Config{}, err
		}
	}
	cfg.RuntimeDir = baseDir
	pidfile := "ashtray.pid"
	if value, ok := raw.Ashtray["pidfile"]; ok {
		var valid bool
		pidfile, valid = value.(string)
		if !valid || pidfile == "" {
			return Config{}, errors.New("ashtray pidfile must be a nonempty string")
		}
		if !strings.HasSuffix(pidfile, ".pid") {
			pidfile += ".pid"
		}
	}
	if filepath.IsAbs(pidfile) {
		cfg.PIDFile = filepath.Clean(pidfile)
	} else {
		cfg.PIDFile = filepath.Join(baseDir, pidfile)
	}
	if value, ok := raw.Ashtray["plugin_path"]; ok {
		list, valid := value.([]any)
		if !valid {
			return Config{}, errors.New("ashtray plugin_path must be a list")
		}
		for _, item := range list {
			path, valid := item.(string)
			if !valid || path == "" {
				return Config{}, errors.New("ashtray plugin_path must contain nonempty directories")
			}
			path, err = filepath.Abs(path)
			if err != nil {
				return Config{}, err
			}
			cfg.PluginPaths = append(cfg.PluginPaths, path)
		}
	}
	homePath, err := filepath.Abs(home)
	if err != nil {
		return Config{}, err
	}
	cfg.PluginPaths = append(cfg.PluginPaths, filepath.Join(homePath, "plugins"))
	plugins := make(map[string]map[string]any)
	for _, plugin := range raw.Plugins {
		name, _ := plugin["name"].(string)
		kind, _ := plugin["type"].(string)
		if name == "" || kind == "" {
			return Config{}, errors.New("each plugin requires name and type")
		}
		if _, exists := plugins[name]; exists {
			return Config{}, fmt.Errorf("duplicate plugin %q", name)
		}
		plugins[name] = plugin
	}
	if len(raw.Probes) == 0 {
		return Config{}, errors.New("no probes specified")
	}
	usedOutputs := make(map[string]bool)
	probeNames := make(map[string]bool)
	graphRefs := make(map[graphGroup]string)
	probeGroupOverrides := make(map[graphGroup]bool)
	for probeIndex, probe := range raw.Probes {
		name, _ := probe["name"].(string)
		kind, _ := probe["type"].(string)
		if name == "" || kind == "" {
			return Config{}, errors.New("each probe requires name and type")
		}
		if _, exists := plugins[name]; exists || probeNames[name] {
			return Config{}, fmt.Errorf("duplicate or conflicting probe name %q", name)
		}
		probeNames[name] = true
		base := map[string]any{}
		if plugin, ok := plugins[kind]; ok {
			base = plugin
			kind, _ = plugin["type"].(string)
		}
		custom := kind != "fping" && kind != "fping_mtr" && kind != "logparse" && kind != "command"
		if custom {
			if _, err := extensions.Resolve(kind, cfg.PluginPaths); err != nil {
				return Config{}, fmt.Errorf("probe %q: %w", name, err)
			}
		}
		merged := mergeConfig(base, probe)
		// The Python daemon routes using the probe declaration, not the merged config.
		outputValue, hasProbeOutput := probe["output"]
		if hasProbeOutput {
			merged["output"] = cloneConfigValue(outputValue)
		} else {
			outputValue = []any{}
		}
		for key, value := range merged {
			if custom {
				continue
			}
			if kind == "fping" {
				switch key {
				case "name", "type", "output", "groups", "count", "period", "interval", "command", "smoke_median", "process_timeout":
					continue
				}
			} else if kind == "fping_mtr" {
				switch key {
				case "name", "type", "output", "count", "period", "interval", "command", "host", "traceroute", "group", "group_field", "default_graph", "smoke_median", "process_timeout", "traceroute_timeout":
					continue
				}
			} else if kind == "command" {
				switch key {
				case "name", "type", "output", "groups", "interval", "command", "count":
					continue
				}
			} else {
				switch key {
				case "name", "type", "output", "path", "backlog", "max_lines", "fields", "include", "exclude", "aggregate", "time_parser", "group", "group_field", "default_graph":
					continue
				}
			}
			if group, ok := value.(map[string]any); ok {
				if _, isGroup := group["hosts"]; isGroup {
					continue
				}
			}
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("probe %q option %q is not yet supported", name, key))
		}
		outputs, ok := outputValue.([]any)
		if !ok {
			return Config{}, fmt.Errorf("probe %q has an invalid output", name)
		}
		hasDashboardOutput := false
		for _, output := range outputs {
			outputName, ok := output.(string)
			if !ok {
				return Config{}, fmt.Errorf("probe %q has an invalid output", name)
			}
			plugin, ok := plugins[outputName]
			if !ok {
				return Config{}, fmt.Errorf("probe %q: unsupported output %q", name, outputName)
			}
			if kind == "logparse" && plugin["type"] == "prometheus" {
				return Config{}, fmt.Errorf("probe %q: prometheus output requires fping data", name)
			}
			outputType, _ := plugin["type"].(string)
			builtinOutput := outputType == "vodka" || outputType == "prometheus" || outputType == "graphite" || outputType == "zeromq" || outputType == "rrd" || outputType == "smokeping_rrd" || outputType == "whisper"
			if !builtinOutput {
				if _, err := extensions.Resolve(outputType, cfg.PluginPaths); err != nil {
					return Config{}, fmt.Errorf("probe %q: unsupported output %q: %w", name, outputName, err)
				}
			}
			if kind == "fping_mtr" && builtinOutput && outputType != "vodka" && outputType != "zeromq" {
				return Config{}, fmt.Errorf("probe %q: output %q does not support fping_mtr data", name, outputName)
			}
			if outputType == "smokeping_rrd" && kind != "fping" {
				return Config{}, fmt.Errorf("probe %q: output %q requires fping data", name, outputName)
			}
			usedOutputs[outputName] = true
			hasDashboardOutput = hasDashboardOutput || outputType == "vodka"
			cfg.ProbeOutputs[name] = append(cfg.ProbeOutputs[name], outputName)
		}
		if custom {
			merged["name"], merged["type"] = name, kind
			cfg.CustomProbes = append(cfg.CustomProbes, extensions.Instance{Name: name, Type: kind, Config: merged})
			continue
		}
		registerProbeGroups := func() error {
			targets, err := probeTargets(name, merged)
			if err != nil {
				return fmt.Errorf("probe %q: %w", name, err)
			}
			cfg.Targets = append(cfg.Targets, targets...)
			groups, err := probeGroups(merged)
			if err != nil {
				return err
			}
			for _, group := range groups {
				if group.name != "" {
					probeGroupOverrides[graphGroup{name, group.name}] = true
				}
				if graph, exists := group.data["default_graph"]; exists && group.name != "" && hasDashboardOutput {
					if err := addGraphReference(graphRefs, name, group.name, graph); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if kind == "logparse" {
			encoded, err := yaml.Marshal(merged)
			if err != nil {
				return Config{}, fmt.Errorf("probe %q: %w", name, err)
			}
			logConfig := logparse.Config{Backlog: 10, MaxLines: 1000, BaseDir: baseDir}
			if err := yaml.Unmarshal(encoded, &logConfig); err != nil {
				return Config{}, fmt.Errorf("probe %q: %w", name, err)
			}
			order := probeFieldOrders[probeIndex]
			baseOrder := pluginFieldOrders[probe["type"].(string)]
			_, baseHasFields := base["fields"].(map[string]any)
			_, probeHasFields := probe["fields"].(map[string]any)
			if !probeHasFields {
				if _, exists := probe["fields"]; !exists {
					order = baseOrder
				}
			} else if baseHasFields {
				order = mergeFieldOrders(baseOrder, order)
			}
			if order.valid && len(order.names) == len(logConfig.Fields) {
				logConfig.FieldOrder = order.names
			} else if len(logConfig.Fields) > 0 {
				cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("probe %q field order could not be preserved; eval fields use alphabetical order", name))
			}
			if _, err := logparse.New(logConfig); err != nil {
				return Config{}, fmt.Errorf("probe %q: %w", name, err)
			}
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("probe %q uses Go regex and arithmetic-only eval; full Python compatibility is not yet supported", name))
			cfg.LogProbes = append(cfg.LogProbes, logConfig)
			target, err := manualTarget(merged)
			if err != nil {
				return Config{}, fmt.Errorf("probe %q: %w", name, err)
			}
			if target != nil {
				cfg.Targets = append(cfg.Targets, *target)
				probeGroupOverrides[graphGroup{target.Source, target.Groups[0]}] = true
				if graph, exists := merged["default_graph"]; exists && hasDashboardOutput {
					if err := addGraphReference(graphRefs, target.Source, target.Groups[0], graph); err != nil {
						return Config{}, err
					}
				}
			}
			continue
		}
		if kind == "command" {
			text, ok := merged["command"].(string)
			if !ok || text == "" {
				return Config{}, fmt.Errorf("probe %q: command is required", name)
			}
			interval := "1m"
			if value, ok := merged["interval"]; ok {
				var valid bool
				interval, valid = value.(string)
				if !valid {
					return Config{}, fmt.Errorf("probe %q: interval must be a string", name)
				}
			}
			duration, err := intervalpkg.Parse(interval)
			if err != nil {
				return Config{}, fmt.Errorf("probe %q: %w", name, err)
			}
			hosts, err := parseHosts(merged)
			if err != nil {
				return Config{}, fmt.Errorf("probe %q: %w", name, err)
			}
			p := commandprobe.Probe{Name: name, Command: text, Hosts: hosts, Interval: duration}
			if err := p.Validate(); err != nil {
				return Config{}, fmt.Errorf("probe %q: %w", name, err)
			}
			if hasDashboardOutput {
				if err := registerProbeGroups(); err != nil {
					return Config{}, err
				}
			}
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("probe %q requires YAML mapping output and adds type/source to command messages", name))
			if hasDashboardOutput {
				cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("probe %q dashboard output requires fping-compatible host and loss fields, and min/avg/max unless loss is 1", name))
			}
			cfg.CommandProbes = append(cfg.CommandProbes, p)
			continue
		}
		count, err := positiveInt(merged, "count", 5)
		if err != nil {
			return Config{}, fmt.Errorf("probe %q: %w", name, err)
		}
		period, err := positiveInt(merged, "period", 20)
		if err != nil {
			return Config{}, fmt.Errorf("probe %q: %w", name, err)
		}
		interval := "1m"
		if value, ok := merged["interval"]; ok {
			interval, ok = value.(string)
			if !ok {
				return Config{}, fmt.Errorf("probe %q: interval must be a string", name)
			}
		}
		duration, err := intervalpkg.Parse(interval)
		if err != nil {
			return Config{}, fmt.Errorf("probe %q: %w", name, err)
		}
		if duration <= 0 {
			return Config{}, fmt.Errorf("probe %q: interval must be positive", name)
		}
		var processTimeout time.Duration
		if value, exists := merged["process_timeout"]; exists {
			text, ok := value.(string)
			if !ok {
				return Config{}, fmt.Errorf("probe %q: process_timeout must be a positive duration string", name)
			}
			processTimeout, err = intervalpkg.Parse(text)
			if err != nil || processTimeout <= 0 {
				return Config{}, fmt.Errorf("probe %q: process_timeout must be a positive duration string", name)
			}
		}
		command := "fping"
		if value, ok := merged["command"]; ok {
			command, ok = value.(string)
			if !ok || command == "" {
				return Config{}, fmt.Errorf("probe %q: invalid command", name)
			}
		}
		smokeMedian := false
		if value, exists := merged["smoke_median"]; exists {
			var valid bool
			smokeMedian, valid = value.(bool)
			if !valid {
				return Config{}, fmt.Errorf("probe %q: smoke_median must be a boolean", name)
			}
		}
		if kind == "fping_mtr" {
			var tracerouteTimeout time.Duration
			if value, exists := merged["traceroute_timeout"]; exists {
				text, ok := value.(string)
				if !ok {
					return Config{}, fmt.Errorf("probe %q: traceroute_timeout must be a positive duration string", name)
				}
				tracerouteTimeout, err = intervalpkg.Parse(text)
				if err != nil || tracerouteTimeout <= 0 {
					return Config{}, fmt.Errorf("probe %q: traceroute_timeout must be a positive duration string", name)
				}
			}
			target, ok := merged["host"].(string)
			if !ok || target == "" || strings.HasPrefix(target, "-") {
				return Config{}, fmt.Errorf("probe %q: invalid traceroute host", name)
			}
			traceroute := "traceroute"
			if value, ok := merged["traceroute"]; ok {
				var valid bool
				traceroute, valid = value.(string)
				if !valid || traceroute == "" {
					return Config{}, fmt.Errorf("probe %q: invalid traceroute command", name)
				}
			}
			cfg.MTRProbes = append(cfg.MTRProbes, fping.MTRProbe{Probe: fping.Probe{Name: name, Command: command, Count: count, Period: period, Interval: duration, ProcessTimeout: processTimeout, SmokeMedian: smokeMedian}, Target: target, Traceroute: traceroute, TracerouteTimeout: tracerouteTimeout})
			displayTarget, err := manualTarget(merged)
			if err != nil {
				return Config{}, fmt.Errorf("probe %q: %w", name, err)
			}
			if displayTarget != nil {
				cfg.Targets = append(cfg.Targets, *displayTarget)
				probeGroupOverrides[graphGroup{displayTarget.Source, displayTarget.Groups[0]}] = true
				if graph, exists := merged["default_graph"]; exists && hasDashboardOutput {
					if err := addGraphReference(graphRefs, displayTarget.Source, displayTarget.Groups[0], graph); err != nil {
						return Config{}, err
					}
				}
			}
			continue
		}
		hosts, err := parseHosts(merged)
		if err != nil {
			return Config{}, fmt.Errorf("probe %q: %w", name, err)
		}
		if err := registerProbeGroups(); err != nil {
			return Config{}, err
		}
		cfg.Probes = append(cfg.Probes, fping.Probe{Name: name, Command: command, Count: count, Period: period, Interval: duration, ProcessTimeout: processTimeout, Hosts: hosts, SmokeMedian: smokeMedian})
	}
	for output := range usedOutputs {
		vodka := plugins[output]
		kind, _ := vodka["type"].(string)
		if kind != "whisper" && kind != "rrd" && kind != "smokeping_rrd" && kind != "zeromq" && kind != "graphite" && kind != "prometheus" && kind != "vodka" {
			cfg.CustomOutputs[output] = extensions.Instance{Name: output, Type: kind, Config: vodka}
			continue
		}
		if vodka["type"] == "whisper" {
			filename, _ := vodka["filename"].(string)
			field, _ := vodka["field"].(string)
			if filename == "" || field == "" {
				return Config{}, fmt.Errorf("whisper %q requires filename and field", output)
			}
			retention := []string{"3s:1d"}
			if value, ok := vodka["retention"]; ok {
				retention, err = stringList(value)
				if err != nil {
					return Config{}, fmt.Errorf("whisper %q retention: %w", output, err)
				}
			}
			aggregation := "average"
			if value, ok := vodka["aggregation_method"]; ok {
				var valid bool
				aggregation, valid = value.(string)
				if !valid {
					return Config{}, fmt.Errorf("whisper %q: invalid aggregation method", output)
				}
			}
			factor := float64(0.5)
			if value, ok := vodka["x_files_factor"]; ok {
				switch value := value.(type) {
				case int:
					factor = float64(value)
				case float64:
					factor = value
				default:
					return Config{}, fmt.Errorf("whisper %q: invalid x_files_factor", output)
				}
			}
			if math.IsNaN(factor) || math.IsInf(factor, 0) || factor < 0 || factor > 1 {
				return Config{}, fmt.Errorf("whisper %q: invalid x_files_factor", output)
			}
			sparse := false
			if value, ok := vodka["sparse"]; ok {
				var valid bool
				sparse, valid = value.(bool)
				if !valid {
					return Config{}, fmt.Errorf("whisper %q: invalid sparse setting", output)
				}
			}
			cfg.Whisper[output] = whisper.Config{BaseDir: baseDir, Filename: filename, Field: field, Retention: retention, AggregationMethod: aggregation, XFilesFactor: float32(factor), Sparse: sparse}
			for key := range vodka {
				switch key {
				case "name", "type", "filename", "field", "retention", "aggregation_method", "x_files_factor", "sparse":
				default:
					cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("whisper %q option %q is not yet supported", output, key))
				}
			}
			continue
		}
		if vodka["type"] == "smokeping_rrd" {
			filename, _ := vodka["filename"].(string)
			step, stepErr := positiveInt(vodka, "step", 0)
			pings, pingsErr := positiveInt(vodka, "pings", 0)
			archives, archivesErr := stringList(vodka["archives"])
			if filename == "" || stepErr != nil || step == 0 || step > math.MaxInt32/2 ||
				pingsErr != nil || pings == 0 || pings > 1000 || archivesErr != nil || len(archives) == 0 {
				return Config{}, fmt.Errorf("smokeping_rrd %q requires filename, positive step, 1-1000 pings and archives", output)
			}
			for _, archive := range archives {
				if !strings.HasPrefix(archive, "RRA:") {
					return Config{}, fmt.Errorf("smokeping_rrd %q: invalid archive %q", output, archive)
				}
			}
			command := "rrdtool"
			if value, exists := vodka["command"]; exists {
				var valid bool
				command, valid = value.(string)
				if !valid || command == "" {
					return Config{}, fmt.Errorf("smokeping_rrd %q: invalid command", output)
				}
			}
			for key := range vodka {
				switch key {
				case "name", "type", "filename", "step", "pings", "archives", "command":
				default:
					return Config{}, fmt.Errorf("smokeping_rrd %q: unsupported option %q", output, key)
				}
			}
			cfg.SmokeRRD[output] = rrd.SmokeConfig{BaseDir: baseDir, Command: command, Filename: filename, Step: step, Pings: pings, Archives: archives}
			continue
		}
		if vodka["type"] == "rrd" {
			filename, _ := vodka["filename"].(string)
			field, _ := vodka["field"].(string)
			step, err := positiveInt(vodka, "step", 0)
			if err != nil || step == 0 || filename == "" || field == "" {
				return Config{}, fmt.Errorf("rrd %q requires filename, field and positive step", output)
			}
			sources, err := stringList(vodka["data_sources"])
			if err != nil {
				return Config{}, fmt.Errorf("rrd %q data_sources: %w", output, err)
			}
			archives, err := stringList(vodka["archives"])
			if err != nil {
				return Config{}, fmt.Errorf("rrd %q archives: %w", output, err)
			}
			command := "rrdtool"
			if value, ok := vodka["command"]; ok {
				var valid bool
				command, valid = value.(string)
				if !valid || command == "" {
					return Config{}, fmt.Errorf("rrd %q: invalid command", output)
				}
			}
			cfg.RRD[output] = rrd.Config{BaseDir: baseDir, Command: command, Filename: filename, Field: field, Step: step, DataSources: sources, Archives: archives}
			for key := range vodka {
				switch key {
				case "name", "type", "filename", "field", "step", "data_sources", "archives", "command":
				default:
					cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("rrd %q option %q is not yet supported", output, key))
				}
			}
			continue
		}
		if vodka["type"] == "zeromq" {
			var zcfg zeromq.Config
			for key, dest := range map[string]*string{"bind": &zcfg.Bind, "connect": &zcfg.Connect} {
				if value, ok := vodka[key]; ok {
					text, valid := value.(string)
					if !valid {
						return Config{}, fmt.Errorf("zeromq %q: invalid %s", output, key)
					}
					*dest = text
				}
			}
			if (zcfg.Bind == "") == (zcfg.Connect == "") {
				return Config{}, fmt.Errorf("zeromq %q requires exactly one of bind or connect", output)
			}
			if zcfg.Connect != "" {
				if err := zeromq.ValidateEndpoint(zcfg.Connect); err != nil {
					return Config{}, fmt.Errorf("zeromq %q: %w", output, err)
				}
			}
			for key := range vodka {
				if key != "name" && key != "type" && key != "bind" && key != "connect" {
					cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("zeromq %q option %q is not yet supported", output, key))
				}
			}
			cfg.ZeroMQ[output] = zcfg
			continue
		}
		if vodka["type"] == "graphite" {
			host := "127.0.0.1"
			prefix := "ashtray"
			proto := "http"
			if value, ok := vodka["graphite_host"]; ok {
				var valid bool
				host, valid = value.(string)
				if !valid || host == "" {
					return Config{}, fmt.Errorf("graphite %q: invalid host", output)
				}
			}
			if value, ok := vodka["prefix"]; ok {
				var valid bool
				prefix, valid = value.(string)
				if !valid {
					return Config{}, fmt.Errorf("graphite %q: invalid prefix", output)
				}
			}
			if value, ok := vodka["proto"]; ok {
				var valid bool
				proto, valid = value.(string)
				if !valid || (proto != "http" && proto != "https") {
					return Config{}, fmt.Errorf("graphite %q: invalid proto", output)
				}
			}
			port := 2003
			if value, ok := vodka["port"]; ok {
				var valid bool
				port, valid = value.(int)
				if !valid || port <= 0 || port > 65535 {
					return Config{}, fmt.Errorf("graphite %q: invalid port", output)
				}
			}
			filename, _ := vodka["filename"].(string)
			field, _ := vodka["field"].(string)
			if filename == "" || field == "" {
				return Config{}, fmt.Errorf("graphite %q requires filename and field", output)
			}
			httpHost := host
			if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
				httpHost = "[" + host + "]"
			}
			if value, ok := vodka["http_port"]; ok {
				port, valid := value.(int)
				if !valid || port <= 0 || port > 65535 {
					return Config{}, fmt.Errorf("graphite %q: invalid http_port", output)
				}
				httpHost = net.JoinHostPort(host, strconv.Itoa(port))
			}
			cfg.Graphite[output] = graphite.Output{Address: net.JoinHostPort(host, strconv.Itoa(port)), Prefix: prefix, Filename: filename, Field: field, HTTPURL: proto + "://" + httpHost}
			for key := range vodka {
				switch key {
				case "name", "type", "graphite_host", "prefix", "filename", "field", "port", "proto", "http_port":
				default:
					cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("graphite %q option %q is not yet supported", output, key))
				}
			}
			continue
		}
		if vodka["type"] == "prometheus" {
			for key := range vodka {
				if key != "name" && key != "type" && key != "port" {
					cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("prometheus %q option %q is not yet supported", output, key))
				}
			}
			port := 9099
			if value, ok := vodka["port"]; ok {
				var valid bool
				port, valid = value.(int)
				if !valid || port < 0 || port > 65535 {
					return Config{}, fmt.Errorf("prometheus %q: invalid port", output)
				}
			}
			cfg.Prometheus[output] = port
			continue
		}
		if cfg.DashboardOutput != "" {
			return Config{}, errors.New("multiple vodka outputs are not yet supported")
		}
		cfg.DashboardOutput = output
		cfg.Bind = "127.0.0.1:7021"
		if apps, ok := vodka["apps"].(map[string]any); ok && len(apps) > 0 {
			configuredTargets, err := distributedTargets(apps)
			if err != nil {
				return Config{}, err
			}
			cfg.Targets = mergeConfiguredTargets(cfg.Targets, configuredTargets, probeGroupOverrides)
			cfg.Layout, err = dashboardLayout(apps)
			if err != nil {
				return Config{}, err
			}
			if cfg.Layout != nil {
				cfg.layoutReload = newLayoutReloader(apps)
			}
			cfg.Warnings = append(cfg.Warnings, "graphsrv graphs, layouts and routes are supported only in part")
			var warnings []string
			cfg.GroupPlots, warnings, err = groupPlots(apps, graphRefs, probeGroupOverrides, cfg.Targets)
			if err != nil {
				return Config{}, err
			}
			cfg.Warnings = append(cfg.Warnings, warnings...)
			cfg.LegacyGraphs = legacyGraphDefinitions(apps)
		} else if len(graphRefs) > 0 {
			cfg.Warnings = append(cfg.Warnings, "default_graph settings are not applied without graphsrv configuration")
		}
		if data, ok := vodka["data"].([]any); ok {
			for _, entry := range data {
				node, ok := entry.(map[string]any)
				if !ok {
					return Config{}, errors.New("invalid vodka data configuration")
				}
				if node["type"] != "fping" && node["type"] != "fping_mtr" && node["type"] != "logparse" {
					return Config{}, fmt.Errorf("unsupported vodka data type %q", node["type"])
				}
				if handlers, ok := node["handlers"].([]any); ok {
					for _, value := range handlers {
						handler, ok := value.(map[string]any)
						if !ok {
							return Config{}, errors.New("invalid vodka data handler")
						}
						if handler["type"] == "store" {
							if container, ok := handler["container"]; ok && container != "list" {
								return Config{}, fmt.Errorf("unsupported vodka store container %q", container)
							}
							var err error
							limit, err := positiveInt(handler, "limit", 500)
							if err != nil {
								return Config{}, err
							}
							kind := node["type"].(string)
							if previous, exists := cfg.HistoryLimits[kind]; exists && previous != limit {
								return Config{}, fmt.Errorf("conflicting history limits for %q", kind)
							}
							cfg.HistoryLimits[kind] = limit
						} else if handler["type"] == "index" && handler["index"] != "host" && handler["index"] != "path" {
							return Config{}, fmt.Errorf("unsupported vodka index %q", handler["index"])
						} else if handler["type"] != "index" {
							return Config{}, fmt.Errorf("unsupported vodka data handler %q", handler["type"])
						}
					}
				}
			}
		}
		if nodes, ok := vodka["plugins"].([]any); ok {
			for _, value := range nodes {
				node, ok := value.(map[string]any)
				if !ok || node["type"] != "flask" {
					return Config{}, errors.New("unsupported vodka plugin")
				}
				cfg.Warnings = append(cfg.Warnings, "Flask server options and custom routes are not yet supported")
				if bind, exists := node["bind"]; exists {
					var ok bool
					cfg.Bind, ok = bind.(string)
					if !ok || cfg.Bind == "" {
						return Config{}, errors.New("invalid HTTP bind address")
					}
				}
			}
		}
	}
	for _, probe := range cfg.Probes {
		for _, name := range cfg.ProbeOutputs[probe.Name] {
			if output, ok := cfg.SmokeRRD[name]; ok && probe.Count != output.Pings {
				return Config{}, fmt.Errorf("probe %q: count %d does not match smokeping_rrd %q pings %d", probe.Name, probe.Count, name, output.Pings)
			}
		}
	}
	for name, plugin := range plugins {
		if !usedOutputs[name] && !probeTypesUsed(name, raw.Probes) {
			switch plugin["type"] {
			case "fping", "fping_mtr", "logparse", "command", "graphite", "prometheus", "zeromq", "whisper", "rrd", "smokeping_rrd", "vodka":
			default:
				return Config{}, fmt.Errorf("unsupported plugin %q of type %q", name, plugin["type"])
			}
		}
	}
	return cfg, nil
}

func probeTypesUsed(name string, probes []map[string]any) bool {
	for _, probe := range probes {
		if probe["type"] == name {
			return true
		}
	}
	return false
}

func readConfig(home string) ([]byte, string, error) {
	var paths []string
	for _, extension := range []string{"yml", "yaml", "json"} {
		path := filepath.Join(home, "config."+extension)
		_, err := os.Stat(path)
		if err == nil {
			paths = append(paths, path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, "", err
		}
	}
	if len(paths) != 1 {
		return nil, "", fmt.Errorf("expected exactly one config.yml, config.yaml or config.json in %q, found %d", home, len(paths))
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		return nil, "", err
	}
	return data, paths[0], nil
}

func positiveInt(node map[string]any, key string, fallback int) (int, error) {
	value, exists := node[key]
	if !exists {
		return fallback, nil
	}

	n, ok := value.(int)
	if !ok || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", key)
	}
	return n, nil
}

func stringList(value any) ([]string, error) {
	list, ok := value.([]any)
	if !ok || len(list) == 0 {
		return nil, errors.New("must be a nonempty list")
	}
	result := make([]string, 0, len(list))
	for _, value := range list {
		text, ok := value.(string)
		if !ok || text == "" {
			return nil, errors.New("must contain nonempty strings")
		}
		result = append(result, text)
	}
	return result, nil
}

func parseHosts(config map[string]any) ([]string, error) {
	groups, err := probeGroups(config)
	if err != nil {
		return nil, err
	}
	var hosts []string
	for _, group := range groups {
		rows, ok := group.data["hosts"].([]any)
		if !ok {
			return nil, errors.New("group hosts must be a list")
		}
		for _, row := range rows {
			host, ok := row.(string)
			if !ok {
				node, isMap := row.(map[string]any)
				if isMap {
					host, ok = node["host"].(string)
				}
			}
			if !ok || host == "" {
				return nil, errors.New("host must be a string or have a host field")
			}
			hosts = append(hosts, host)
		}
	}
	if len(hosts) == 0 {
		return nil, errors.New("no hosts specified")
	}
	return hosts, nil
}
