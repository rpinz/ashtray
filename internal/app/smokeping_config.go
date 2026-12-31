package app

import (
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/fping"
	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/web"
)

// LoadSmokePingConfig translates the supported native SmokePing configuration.
func LoadSmokePingConfig(home, path string) (Config, error) {
	return LoadSmokePingConfigFiltered(home, path, nil)
}

// LoadSmokePingConfigFiltered loads native configuration with target filters.
func LoadSmokePingConfigFiltered(home, path string, filters []string) (Config, error) {
	return loadSmokePingConfig(home, path, filters, "", nil)
}

// LoadSmokePingSenderConfig additionally selects targets assigned to a sender.
func LoadSmokePingSenderConfig(home, path string, filters []string, sender string) (Config, error) {
	return loadSmokePingConfig(home, path, filters, sender, nil)
}

// LoadSmokePingSenderAssignments selects receiver-approved targets from local configuration.
func LoadSmokePingSenderAssignments(home, path, sender string, assignments []smokeping.SenderAssignment) (Config, error) {
	if sender == "" || len(assignments) == 0 {
		return Config{}, fmt.Errorf("sender assignments must not be empty")
	}
	return loadSmokePingConfig(home, path, nil, sender, assignments)
}

func smokeSenderProbeConfig(cfg Config, source, sender string) *smokeping.SenderProbeConfig {
	settings := cfg.SmokeSenderConfigs[source]
	if settings == nil || cfg.SmokeSerialSchedule != nil {
		return settings
	}
	offset := cfg.SmokeNativeSlaves[sender].ProbeOffsetOverrides[settings.Probe]
	step := cfg.SmokeNativeSlaves[sender].ProbeStepOverrides[settings.Probe]
	if offset == "" && step == 0 {
		return settings
	}
	result := *settings
	if offset != "" {
		result.Offset = offset
	}
	if step != 0 {
		result.Step = step
	}
	return &result
}

func loadSmokePingConfig(home, path string, filters []string, sender string, assignments []smokeping.SenderAssignment) (Config, error) {
	native, err := smokeping.ParseFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("parse SmokePing config: %w", err)
	}
	if assignments != nil {
		byPath := make(map[string]smokeping.Target, len(native.Targets))
		for _, target := range native.Targets {
			byPath[target.Path] = target
		}
		seen := make(map[string]bool, len(assignments))
		for _, assignment := range assignments {
			target, ok := byPath[assignment.Path]
			if !ok || seen[assignment.Path] {
				return Config{}, fmt.Errorf("sender assignment %q is missing or duplicated in local configuration", assignment.Path)
			}
			if target.Dynamic {
				return Config{}, fmt.Errorf("sender assignment %q uses an unsupported dynamic target", assignment.Path)
			}
			probe := native.Probes[target.Probe]
			pings := native.Pings
			if probe.Pings != 0 {
				pings = probe.Pings
			}
			if target.Pings != 0 {
				pings = target.Pings
			}
			if pings != assignment.Pings {
				return Config{}, fmt.Errorf("sender assignment %q ping count differs from local configuration", assignment.Path)
			}
			seen[assignment.Path] = true
			filters = append(filters, regexp.QuoteMeta("/"+assignment.Path)+"$")
		}
	}
	native, err = smokeping.FilterTargets(native, filters)
	if err != nil {
		return Config{}, err
	}
	if sender != "" && assignments == nil && native.HasSlaveAssignments {
		native, err = smokeping.FilterTargetsForSender(native, sender)
		if err != nil {
			return Config{}, err
		}
	}
	return translateSmokePingConfig(home, path, native, sender)
}

func translateSmokePingConfig(home, path string, native smokeping.Config, sender string) (Config, error) {
	home, err := filepath.Abs(home)
	if err != nil {
		return Config{}, err
	}
	var webhooks []smokeping.AlertWebhookConfig
	if sender == "" && native.AlertWebhookFile != "" {
		webhookFile := native.AlertWebhookFile
		if !filepath.IsAbs(webhookFile) {
			webhookFile = filepath.Join(filepath.Dir(path), webhookFile)
		}
		webhooks, err = smokeping.ReadAlertWebhooks(webhookFile)
		if err != nil {
			return Config{}, fmt.Errorf("General.alert_webhook_file: %w", err)
		}
	}
	var certificateWebhooks []smokeping.AlertWebhookConfig
	if sender != "" && len(native.CertificateWatches) != 0 && native.AlertWebhookFile != "" {
		webhookFile := native.AlertWebhookFile
		if !filepath.IsAbs(webhookFile) {
			webhookFile = filepath.Join(filepath.Dir(path), webhookFile)
		}
		certificateWebhooks, err = smokeping.ReadAlertWebhooks(webhookFile)
		if err != nil {
			return Config{}, fmt.Errorf("General.alert_webhook_file for certificate watches: %w", err)
		}
	}
	secretPath := native.SlaveSecrets
	if secretPath != "" && !filepath.IsAbs(secretPath) {
		secretPath = filepath.Join(filepath.Dir(path), secretPath)
	}
	cfg := Config{
		RuntimeDir: home, PIDFile: filepath.Join(home, "ashtray-go.pid"),
		Bind: "127.0.0.1:7021", Limit: 500, DashboardOutput: "vodka",
		HistoryLimits: make(map[string]int), ProbeOutputs: make(map[string][]string),
		SmokeRRD:            make(map[string]rrd.SmokeConfig),
		SmokeAlerts:         make(map[string]smokeping.AlertOutputConfig),
		SmokeRemoteAlerts:   make(map[string]smokeping.AlertOutputConfig),
		SmokeSchedules:      make(map[string]SmokeSchedule),
		SmokeRawLogs:        make(map[string]smokeping.RawLogConfig),
		SmokeRemoteRawLogs:  make(map[string]smokeping.RawLogConfig),
		SmokeTargets:        make(map[string]smokeping.SlaveTarget),
		SmokeSenderConfigs:  make(map[string]*smokeping.SenderProbeConfig),
		SmokeDynamicDir:     native.DynamicDir,
		SmokeDynamicTargets: make(map[string]string),
		SmokeTargetSlaves:   make(map[string][]string), SmokeHasSlaveAssignments: native.HasSlaveAssignments,
		SmokeSlaveSecrets: secretPath, SmokeNativeSlaves: native.Slaves,
		TargetSearchLiteral: native.LiteralSearch,
		SmokeGraphTextColor: native.GraphTextColor, SmokeGraphBorderColor: native.GraphBorderColor,
		SmokeGraphBackgroundColor: native.GraphBackgroundColor,
		SmokeGraphNoBorders:       native.GraphNoBorders,
		SmokeOverviewRange:        native.OverviewRange, SmokeOverviewWidth: native.OverviewWidth, SmokeOverviewHeight: native.OverviewHeight,
		SmokeOverviewMaxRTT:      native.OverviewMaxRTT,
		SmokeOverviewMedianColor: native.OverviewMedianColor,
		SmokeMultihostColors:     native.MultihostColors,
		SmokeOverviewTimeFormat:  native.OverviewTimeFormat, SmokeDetailTimeFormat: native.DetailTimeFormat,
		SmokeDetailNoDataColor:    native.DetailNoDataColor,
		SmokeDetailLossBackground: native.DetailLossBackground,
		SmokeDetailLossColors:     append([]smokeping.DetailLossColor(nil), native.DetailLossColors...),
		SmokeDetailUptimeColors:   append([]smokeping.DetailUptimeColor(nil), native.DetailUptimeColors...),
		SmokeDetailLogarithmic:    native.DetailLogarithmic,
		SmokeDetailMaxRTT:         native.DetailMaxRTT,
		SmokeDetailWidth:          native.DetailWidth, SmokeDetailHeight: native.DetailHeight, SmokeUnisonTolerance: native.UnisonTolerance,
		Layout: &web.Layout{IndexColumns: 3, IndexRows: 3, IndexTitle: native.TargetTitle, IndexRemark: native.TargetRemark, Rows: []web.LayoutRow{
			{Height: 50, Columns: []web.LayoutColumn{{Width: 12, Kind: "smoke", Name: "Latency distribution"}}},
		}},
		Warnings: append([]string(nil), native.Warnings...),
	}
	cfg.SmokeCertificateWatches = append(cfg.SmokeCertificateWatches, native.CertificateWatches...)
	cfg.SmokeCertificateWebhooks = append(cfg.SmokeCertificateWebhooks, certificateWebhooks...)
	if sender == "" {
		cfg.SmokeSenderStaleAfter = native.SenderStaleAfter
		if native.SenderSilenceAlert {
			if len(native.AlertRecipients) == 0 && len(webhooks) == 0 {
				return Config{}, errors.New("General.sender_silence_alert requires global alert recipients or webhooks")
			}
			cfg.SmokeSenderSilenceAlert = &smokeping.SenderFreshnessAlertConfig{
				Recipients: native.AlertRecipients, From: native.AlertFrom, Sendmail: native.Sendmail,
				MailHosts: native.MailHosts, MailUser: native.MailUser, MailPass: native.MailPass, Webhooks: webhooks,
			}
		}
	}
	if native.SyslogFacility != "" {
		cfg.Logging, err = logging.NativeSyslogConfig(native.SyslogFacility, native.SyslogPriority)
		if err != nil {
			return Config{}, fmt.Errorf("native syslog configuration: %w", err)
		}
	}
	cfg.SmokeChartsMenu, cfg.SmokeChartsTitle = native.ChartsMenu, native.ChartsTitle
	for _, chart := range native.Charts {
		cfg.SmokeCharts = append(cfg.SmokeCharts, web.SmokeChart{Menu: chart.Menu, Title: chart.Title, Sorter: chart.Sorter, Format: chart.Format, Entries: chart.Entries})
	}
	for _, graph := range native.DetailRanges {
		cfg.SmokeDetailRanges = append(cfg.SmokeDetailRanges, web.SmokeHistoryRange{Label: graph.Label, Range: graph.Range})
	}
	cfg.Warnings = append(cfg.Warnings, "SmokePing configuration support is limited to FPing, FPing6, RemoteFPing, NFSping, DNS, AnotherDNS, AnotherSSH, SSH, EchoPing variants, Curl, AnotherCurl, WebProxyFilter, Qstat, IRTT, SipSak, SendEmail, TCPPing and TraceroutePing; the Go dashboard defaults to localhost:7021 and uses a separate PID file")
	if native.SerialProbes {
		offset := native.Offset
		if offset == "" {
			offset = "random"
		}
		duration, err := smokeOffset(native.Step, offset)
		if err != nil {
			return Config{}, err
		}
		cfg.SmokeSerialSchedule = &SmokeSchedule{Step: time.Duration(native.Step) * time.Second, Offset: duration}
		for name, probe := range native.Probes {
			if probe.Step != 0 || probe.Offset != "" {
				cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("SmokePing probe-specific step/offset for %s is ignored in concurrentprobes = no, matching SmokePing single-process mode", name))
			}
		}
		for name, slave := range native.Slaves {
			for probe := range slave.ProbeOffsetOverrides {
				cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("SmokePing sender %s offset override for %s is ignored in concurrentprobes = no", name, probe))
			}
			for probe := range slave.ProbeStepOverrides {
				cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("SmokePing sender %s step override for %s is ignored in concurrentprobes = no", name, probe))
			}
		}
	} else {
		for name, slave := range native.Slaves {
			for probeName, step := range slave.ProbeStepOverrides {
				baseStep := native.Step
				if probe := native.Probes[probeName]; probe.Step != 0 {
					baseStep = probe.Step
				}
				if step > baseStep*2 {
					cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("SmokePing sender %s step override for %s exceeds the receiver RRD heartbeat; samples may be unknown", name, probeName))
				}
			}
		}
	}
	offsets := make(map[string]time.Duration)
	for _, target := range native.Targets {
		probe := native.Probes[target.Probe]
		binary := native.Slaves[sender].BinaryOverrides[target.Probe]
		senderOffset := native.Slaves[sender].ProbeOffsetOverrides[target.Probe]
		senderStep := native.Slaves[sender].ProbeStepOverrides[target.Probe]
		if sender != "" && (binary != "" || senderOffset != "" || senderStep != 0) {
			overridden := *probe
			if binary != "" {
				overridden.Binary = binary
			}
			if senderOffset != "" {
				overridden.Offset = senderOffset
			}
			if senderStep != 0 {
				overridden.Step = senderStep
			}
			probe = &overridden
		}
		step, pings := native.Step, native.Pings
		if probe.Step != 0 && !native.SerialProbes {
			step = probe.Step
		}
		if probe.Pings != 0 {
			pings = probe.Pings
		}
		if target.Pings != 0 {
			pings = target.Pings
		}
		id := smokeSourceID(target.Path)
		offset := probe.Offset
		if offset == "" || native.SerialProbes {
			offset = native.Offset
		}
		if native.SerialProbes {
			if offset == "" {
				offset = "random"
			}
		} else if offset != "" {
			duration, exists := offsets[target.Probe]
			if !exists {
				var err error
				duration, err = smokeOffset(step, offset)
				if err != nil {
					return Config{}, err
				}
				offsets[target.Probe] = duration
			}
			cfg.SmokeSchedules[id] = SmokeSchedule{Step: time.Duration(step) * time.Second, Offset: duration}
		}
		cfg.SmokeTargets[id] = smokeping.SlaveTarget{Path: target.Path, Host: target.Host, Pings: pings}
		if (target.Probe == "FPing" || target.Probe == "FPing6" || target.Probe == "RemoteFPing") && !target.Dynamic {
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Protocol: probe.Protocol,
				SourceAddress: probe.SourceAddress, Interface: probe.Interface, TOS: probe.TOS, FWMark: probe.FWMark,
				Step: step, MinIntervalMillis: probe.MinIntervalMillis, PacketSize: probe.PacketSize,
				HostIntervalMillis: probe.HostIntervalMillis, TimeoutMillis: probe.TimeoutMillis,
				ProcessTimeout: probe.ProcessTimeout, BlazeMode: probe.BlazeMode, UseStdout: probe.UseStdout,
			}
		} else if target.Probe == "NFSping" {
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Step: step, MinIntervalMillis: probe.MinIntervalMillis,
				HostIntervalMillis: probe.HostIntervalMillis, TimeoutMillis: probe.TimeoutMillis, BlazeMode: probe.BlazeMode, NFSTCP: probe.NFSTCP,
			}
		} else if target.Probe == "DNS" {
			settings := &smokeping.SenderProbeConfig{Host: target.Host, Probe: target.Probe, Offset: offset, Step: step}
			if target.DNSTransport == "" {
				settings.DNSLookup, settings.DNSServer, settings.DNSTimeout = target.Lookup, target.Server, target.DNSTimeout
				settings.DNSRequireNoError, settings.DNSRequireAnswers = target.DNSRequireNoError, target.DNSRequireAnswers
			} else {
				settings.DNSTransport = target.DNSTransport
			}
			cfg.SmokeSenderConfigs[id] = settings
		} else if target.Probe == "AnotherDNS" {
			options := target.AnotherDNS
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Step: step, AnotherDNS: &options,
			}
		} else if target.Probe == "AnotherSSH" {
			options := target.AnotherSSH
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Step: step, AnotherSSH: &options,
			}
		} else if target.Probe == "SSH" {
			options := target.SSH
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Step: step, SSH: &options,
			}
		} else if target.Probe == "TCPPing" {
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Step: step, TCPPort: target.Port,
			}
		} else if target.Probe == "TraceroutePing" {
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Step: step,
				TraceroutePing: &smokeping.SenderTraceroutePingConfig{
					DestHost: target.TraceDestHost, MinTTL: target.TraceMinTTL, MaxTTL: target.TraceMaxTTL, Wait: target.TraceWait,
				},
			}
		} else if target.Probe == "IRTT" {
			options := target.IRTT
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Step: step, IRTT: &options,
			}
		} else if target.Probe == "Qstat" {
			options := probe.Qstat
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Step: step, Qstat: &options,
			}
		} else if target.Probe == "SipSak" {
			options := target.SipSak
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Step: step, SipSak: &options,
			}
		} else if supportsAutomaticEchoPing(target.Probe) {
			options := target.EchoPing
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Step: step,
				EchoPing: &smokeping.SenderEchoPingConfig{
					Timeout: options.Timeout, WaitTime: options.WaitTime, Size: options.Size, Fill: options.Fill,
					Priority: options.Priority, TOS: options.TOS, IPVersion: options.IPVersion, UDP: options.UDP,
				},
			}
		} else if target.Probe == "WebProxyFilter" {
			options := target.WebProxyFilter
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Step: step,
				WebProxyFilter: &smokeping.SenderWebProxyFilterConfig{
					DenyREText: options.DenyREText, MoreHosts: append([]string(nil), options.MoreHosts...),
					Timeout: options.Timeout, MinInterval: options.MinInterval, UserAgent: options.UserAgent, MaxSize: options.MaxSize,
				},
			}
		} else if target.Probe == "SendEmail" {
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Step: step,
				SendEmail: &smokeping.SenderSendEmailConfig{Options: probe.SendEmail, Port: target.Port},
			}
		} else if target.Probe == "Curl" || target.Probe == "AnotherCurl" || smokeping.IsEchoPing(target.Probe) {
			cfg.SmokeSenderConfigs[id] = &smokeping.SenderProbeConfig{
				Host: target.Host, Probe: target.Probe, Offset: offset, Step: step,
			}
		}
		dynamicAddressFile := ""
		if target.Dynamic {
			dynamicAddressFile = filepath.Join(native.DynamicDir, filepath.FromSlash(target.Path)+".adr")
			cfg.SmokeDynamicTargets[target.Path] = target.DynamicSecretHash
		}
		cfg.SmokeTargetSlaves[id] = append([]string(nil), target.Slaves...)
		if len(target.Alerts) != 0 {
			cfg.SmokeRemoteAlerts[id] = smokeping.AlertOutputConfig{Target: target, Alerts: native.Alerts, Recipients: native.AlertRecipients, From: native.AlertFrom, Sendmail: native.Sendmail, MailHosts: native.MailHosts, MailUser: native.MailUser, MailPass: native.MailPass, Webhooks: webhooks}
		}
		output := "rrd_" + id
		if target.RawLog != "" {
			cfg.SmokeRemoteRawLogs[id] = smokeping.RawLogConfig{
				Base: filepath.Join(native.DataDir, filepath.FromSlash(target.Path)), Format: target.RawLog,
				Source: id, Host: target.Host, Pings: pings,
			}
		}
		if !target.NoMasterPoll || sender != "" {
			if smokeping.IsEchoPing(target.Probe) {
				cfg.SmokeEchoPingProbes = append(cfg.SmokeEchoPingProbes, smokeping.EchoPingProbe{
					Name: id, Host: target.Host, Command: probe.Binary, Options: target.EchoPing,
					Count: pings, Interval: time.Duration(step) * time.Second,
				})
			} else if target.Probe == "AnotherSSH" {
				cfg.SmokeAnotherSSHProbes = append(cfg.SmokeAnotherSSHProbes, smokeping.AnotherSSHProbe{
					Name: id, Host: target.Host, Options: target.AnotherSSH,
					Count: pings, Interval: time.Duration(step) * time.Second,
				})
			} else if target.Probe == "SSH" {
				cfg.SmokeSSHProbes = append(cfg.SmokeSSHProbes, smokeping.SSHProbe{
					Name: id, Command: probe.Binary, Host: target.Host, InitHost: probe.SSHInitHost, Options: target.SSH,
					Count: pings, Interval: time.Duration(step) * time.Second,
				})
			} else if target.Probe == "AnotherDNS" {
				cfg.SmokeAnotherDNSProbes = append(cfg.SmokeAnotherDNSProbes, smokeping.AnotherDNSProbe{
					Name: id, Host: target.Host, Options: target.AnotherDNS,
					Count: pings, Interval: time.Duration(step) * time.Second,
				})
			} else if target.Probe == "SipSak" {
				cfg.SmokeSipSakProbes = append(cfg.SmokeSipSakProbes, smokeping.SipSakProbe{
					Name: id, Command: probe.Binary, Host: target.Host, Options: target.SipSak,
					Count: pings, Interval: time.Duration(step) * time.Second,
				})
			} else if target.Probe == "Qstat" {
				cfg.SmokeQstatProbes = append(cfg.SmokeQstatProbes, smokeping.QstatProbe{
					Name: id, Command: probe.Binary, Host: target.Host, Options: probe.Qstat,
					Count: pings, Interval: time.Duration(step) * time.Second,
				})
			} else if target.Probe == "IRTT" {
				cfg.SmokeIRTTProbes = append(cfg.SmokeIRTTProbes, smokeping.IRTTProbe{
					Name: id, Command: probe.Binary, Host: target.Host, Options: target.IRTT,
					Count: pings, Interval: time.Duration(step) * time.Second,
				})
			} else if target.Probe == "NFSping" {
				cfg.SmokeNFSProbes = append(cfg.SmokeNFSProbes, smokeping.NFSpingProbe{
					Name: id, Command: probe.Binary, Host: target.Host, Count: pings, Interval: time.Duration(step) * time.Second,
					MinIntervalMillis: probe.MinIntervalMillis, HostIntervalMillis: probe.HostIntervalMillis, TimeoutMillis: probe.TimeoutMillis,
					BlazeMode: probe.BlazeMode, TCP: probe.NFSTCP,
				})
			} else if target.Probe == "SendEmail" {
				cfg.SmokeSendEmailProbes = append(cfg.SmokeSendEmailProbes, smokeping.SendEmailProbe{
					Name: id, Host: target.Host, Port: target.Port, Options: probe.SendEmail,
					Count: pings, Interval: time.Duration(step) * time.Second,
				})
			} else if target.Probe == "DNS" {
				cfg.SmokeDNSProbes = append(cfg.SmokeDNSProbes, smokeping.DNSProbe{
					Name: id, Command: probe.Binary, Host: target.Host, Lookup: target.Lookup, Server: target.Server,
					Count: pings, Interval: time.Duration(step) * time.Second, Timeout: target.DNSTimeout,
					RequireNoError: target.DNSRequireNoError, RequireAnswers: target.DNSRequireAnswers,
					Transport: target.DNSTransport, Endpoint: target.DNSEndpoint, TLSServerName: target.DNSTLSServerName,
					RecordType: target.DNSRecordType, Port: target.DNSPort,
				})
			} else if target.Probe == "Curl" || target.Probe == "AnotherCurl" {
				cfg.SmokeCurlProbes = append(cfg.SmokeCurlProbes, smokeping.CurlProbe{
					Name: id, Command: probe.Binary, Host: target.Host, Options: target.Curl,
					Count: pings, Interval: time.Duration(step) * time.Second,
				})
			} else if target.Probe == "WebProxyFilter" {
				cfg.SmokeWebProxyFilterProbes = append(cfg.SmokeWebProxyFilterProbes, smokeping.WebProxyFilterProbe{
					Name: id, Host: target.Host, Options: target.WebProxyFilter,
					Count: pings, Interval: time.Duration(step) * time.Second,
				})
			} else if target.Probe == "TCPPing" {
				cfg.SmokeTCPProbes = append(cfg.SmokeTCPProbes, smokeping.TCPPingProbe{
					Name: id, Command: probe.Binary, Host: target.Host, Port: target.Port,
					Count: pings, Interval: time.Duration(step) * time.Second,
				})
			} else if target.Probe == "TraceroutePing" {
				cfg.SmokeTraceroutePingProbes = append(cfg.SmokeTraceroutePingProbes, smokeping.TraceroutePingProbe{
					Name: id, Command: probe.Binary, Host: target.Host, DestHost: target.TraceDestHost,
					MinTTL: target.TraceMinTTL, MaxTTL: target.TraceMaxTTL, Wait: target.TraceWait,
					Count: pings, Interval: time.Duration(step) * time.Second,
				})
			} else {
				var commandArgs []string
				if target.Probe == "RemoteFPing" {
					if probe.RemoteUser != "" {
						commandArgs = append(commandArgs, "-l"+probe.RemoteUser)
					}
					if probe.RemotePort != 0 {
						commandArgs = append(commandArgs, fmt.Sprintf("-p%d", probe.RemotePort))
					}
					commandArgs = append(commandArgs, probe.RemoteHost, probe.RemoteBinary)
				}
				cfg.Probes = append(cfg.Probes, fping.Probe{
					Name: id, Command: probe.Binary, CommandArgs: commandArgs, Hosts: []string{target.Host}, Count: pings,
					Period: 20, Interval: time.Duration(step) * time.Second, ProcessTimeout: probe.ProcessTimeout, SmokeMedian: true, SmokeMode: true,
					SmokeOptions:       fping.SmokeOptions{MinIntervalMillis: &probe.MinIntervalMillis, HostIntervalMillis: probe.HostIntervalMillis, TimeoutMillis: probe.TimeoutMillis, PacketSize: probe.PacketSize, Protocol: probe.Protocol, BlazeMode: probe.BlazeMode, UseStdout: probe.UseStdout, SourceAddress: probe.SourceAddress, Interface: probe.Interface, TOS: probe.TOS, FWMark: probe.FWMark},
					DynamicAddressFile: dynamicAddressFile, DynamicTargetHost: target.Host,
				})
			}
			cfg.ProbeOutputs[id] = []string{"vodka"}
			if target.RawLog != "" {
				rawOutput := "rawlog_" + id
				cfg.ProbeOutputs[id] = append(cfg.ProbeOutputs[id], rawOutput)
				cfg.SmokeRawLogs[rawOutput] = cfg.SmokeRemoteRawLogs[id]
			}
			cfg.ProbeOutputs[id] = append(cfg.ProbeOutputs[id], output)
			if len(target.Alerts) != 0 {
				alertOutput := "alerts_" + id
				cfg.ProbeOutputs[id] = append(cfg.ProbeOutputs[id], alertOutput)
				cfg.SmokeAlerts[alertOutput] = cfg.SmokeRemoteAlerts[id]
			}
		}
		cfg.Targets = append(cfg.Targets, web.Target{Source: id, Host: target.Host, Name: target.Path + " / " + target.Label, FriendlyName: target.Label, Groups: []string{"targets"}})
		cfg.GroupPlots = append(cfg.GroupPlots, web.GroupPlot{Source: id, Name: "targets", DisplayName: target.Path + " / " + target.Label, Field: "median", Presentation: &web.GraphPresentation{FormatY: "ms"}})
		filename := filepath.Join(native.DataDir, filepath.FromSlash(target.Path)+".rrd")
		filename = strings.NewReplacer("{", "{{", "}", "}}").Replace(filename)
		cfg.SmokeRRD[output] = rrd.SmokeConfig{
			BaseDir: home, Command: "rrdtool", Filename: filename, Step: step, Pings: pings,
			Archives: append([]string(nil), native.Archives...), CreateDirs: true, DynamicAddressFile: dynamicAddressFile,
		}
	}
	targets := make(map[string]smokeping.Target, len(native.Targets))
	for _, target := range native.Targets {
		targets[target.Path] = target
	}
	for _, comparison := range native.Comparisons {
		entry := web.SmokeComparisonTarget{Source: smokeSourceID(comparison.Path), Group: "targets", Label: comparison.Path + " / " + comparison.Label}
		for _, reference := range comparison.References {
			target := targets[reference.Path]
			member := web.SmokeComparisonMember{Source: smokeSourceID(reference.Path), Host: target.Host, Label: target.Path + " / " + target.Label}
			if reference.Sender != "" {
				member.Source += "~" + reference.Sender
				label := native.Slaves[reference.Sender].DisplayName
				if label == "" {
					label = reference.Sender
				}
				member.Label += " / " + label
			}
			entry.Members = append(entry.Members, member)
		}
		cfg.SmokeComparisons = append(cfg.SmokeComparisons, entry)
	}
	for _, node := range native.TargetNodes {
		entry := web.TargetNode{Label: node.Label, Title: node.Title, Remark: node.Remark, Depth: strings.Count(node.Path, "/"), Hidden: node.Hidden}
		if node.Measured {
			entry.Source = smokeSourceID(node.Path)
			entry.Group = "targets"
		}
		cfg.TargetTree = append(cfg.TargetTree, entry)
	}
	for _, hierarchy := range native.Hierarchies {
		cfg.TargetTree = append(cfg.TargetTree, web.TargetNode{Label: hierarchy.Title, Hierarchy: hierarchy.Name, Alternate: true, HierarchyHeader: true})
		for _, node := range hierarchy.Nodes {
			entry := web.TargetNode{Label: node.Label, Title: node.Title, Remark: node.Remark,
				Depth: strings.Count(node.Path, "/"), Hidden: node.Hidden, Alternate: true, Hierarchy: hierarchy.Name}
			if node.Measured {
				entry.Source = smokeSourceID(node.RealPath)
				entry.Group = "targets"
			}
			cfg.TargetTree = append(cfg.TargetTree, entry)
		}
	}
	if sender == "" && native.DualStackFile != "" {
		cfg.SmokeDualStackComparisons, err = loadNativeSmokeDualStackComparisons(path, native.DualStackFile, cfg)
		if err != nil {
			return Config{}, fmt.Errorf("General.dualstack_file: %w", err)
		}
	}
	return cfg, nil
}

func smokeSourceID(path string) string {
	return "smoke_" + base64.RawURLEncoding.EncodeToString([]byte(path))
}
