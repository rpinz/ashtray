package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rpinz/ashtray/internal/extensions"
	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/logparse"
	"github.com/rpinz/ashtray/internal/message"
	probeutil "github.com/rpinz/ashtray/internal/probe"
	promoutput "github.com/rpinz/ashtray/internal/prometheus"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/timeseries"
	"github.com/rpinz/ashtray/internal/web"
	"github.com/rpinz/ashtray/internal/whisper"
	"github.com/rpinz/ashtray/internal/zeromq"
	"github.com/rpinz/ashtray/pluginapi"
)

// Run serves the dashboard and runs the configured probes until cancellation.
func Run(ctx context.Context, listener net.Listener, cfg Config) (result error) {
	return RunReady(ctx, listener, cfg, nil)
}

// RunReady calls ready once outputs and servers have been initialized.
func RunReady(ctx context.Context, listener net.Listener, cfg Config, ready func()) (result error) {
	return RunReadyReload(ctx, listener, cfg, ready, nil, nil)
}

// RunReadyReload supports in-place fping interval and layout reloads for Ashtray config.
// The loader and reload channel must either both be provided or both be nil.
func RunReadyReload(ctx context.Context, listener net.Listener, cfg Config, ready func(), reload <-chan os.Signal, load func() (Config, error)) (result error) {
	return RunReadyManagedReload(ctx, listener, cfg, ready, reload, load, nil, nil)
}

// RunReadyManagedReload can hand unsupported in-place changes to a supervisor.
// A successful handover callback stops this runtime before returning.
func RunReadyManagedReload(ctx context.Context, listener net.Listener, cfg Config, ready func(), reload <-chan os.Signal, load func() (Config, error), handover func(context.Context, Config) error, applied func(context.Context, Config)) (result error) {
	if err := ValidateLegacyDynamicRegistration(cfg); err != nil {
		return err
	}
	if cfg.SmokeMaster != nil && cfg.SmokeMaster.TLS == nil && !cfg.SmokeMaster.AllowProtocol2HTTP {
		return errors.New("SmokePing receiver requires TLS; plaintext protocol-2 requires explicit opt-in")
	}
	if (reload == nil) != (load == nil) {
		return errors.New("reload channel and loader must be supplied together")
	}
	if len(cfg.Probes) == 0 && len(cfg.SmokeSendEmailProbes) == 0 && len(cfg.SmokeDNSProbes) == 0 && len(cfg.SmokeQstatProbes) == 0 && len(cfg.SmokeSipSakProbes) == 0 && len(cfg.SmokeIRTTProbes) == 0 && len(cfg.SmokeNFSProbes) == 0 && len(cfg.SmokeAnotherDNSProbes) == 0 && len(cfg.SmokeAnotherSSHProbes) == 0 && len(cfg.SmokeSSHProbes) == 0 && len(cfg.SmokeEchoPingProbes) == 0 && len(cfg.SmokeCurlProbes) == 0 && len(cfg.SmokeWebProxyFilterProbes) == 0 && len(cfg.SmokeTCPProbes) == 0 && len(cfg.SmokeTraceroutePingProbes) == 0 && len(cfg.MTRProbes) == 0 && len(cfg.CommandProbes) == 0 && len(cfg.LogProbes) == 0 && len(cfg.CustomProbes) == 0 && (len(cfg.SmokeTargets) == 0 || (cfg.DashboardOutput == "" && cfg.SmokeMaster == nil)) {
		return errors.New("no probes specified")
	}
	auth, err := web.LoadDashboardAuth(cfg.DashboardAuthFile)
	if err != nil {
		return err
	}
	timingDiagnostics, err := timingDiagnosticsFromEnvironment(cfg, auth)
	if err != nil {
		return fmt.Errorf("timing diagnostics: %w", err)
	}
	metricsAuth, err := web.LoadMetricsAuth(cfg.MetricsAuthFile)
	if err != nil {
		return err
	}
	maintenance, err := LoadLocalMaintenancePauseFromEnvironment(cfg)
	if err != nil {
		return fmt.Errorf("maintenance: %w", err)
	}
	perlSenderExports, err := loadPerlSenderExports(cfg)
	if err != nil {
		return fmt.Errorf("Perl sender export: %w", err)
	}
	publicSelections, err := loadPublicStatusConfig(cfg)
	if err != nil {
		return fmt.Errorf("public status: %w", err)
	}
	diagnostics, err := newIncidentDiagnostics(cfg, auth)
	if err != nil {
		return fmt.Errorf("incident diagnostics: %w", err)
	}
	if diagnostics != nil {
		defer diagnostics.manager.Close()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := PreflightProbes(ctx, cfg); err != nil {
		return err
	}
	publicStatus := newPublicStatusRuntime(cfg, publicSelections)
	defer func() { result = errors.Join(result, publicStatus.close()) }()
	if publicStatus != nil && cfg.DashboardAuthFile == "" {
		logging.Printf("ashtray.publicstatus", "WARNING", "dashboard authentication is disabled; restrict private dashboard routes with an external proxy or network policy")
	}
	var runners []probeRunner
	var reloadIntervals atomic.Pointer[map[string]time.Duration]
	reloadEnabled := reload != nil
	if reloadEnabled {
		intervals := make(map[string]time.Duration, len(cfg.Probes))
		for _, probe := range cfg.Probes {
			intervals[probe.Name] = probe.Interval
		}
		reloadIntervals.Store(&intervals)
	}
	for _, probe := range cfg.Probes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeDNSProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeSendEmailProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeQstatProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeSipSakProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeIRTTProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeNFSProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeAnotherDNSProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeAnotherSSHProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeSSHProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeEchoPingProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeCurlProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeWebProxyFilterProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeTCPProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.SmokeTraceroutePingProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, probe.Once})
	}
	for _, probe := range cfg.MTRProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, nil})
	}
	for _, probe := range cfg.CommandProbes {
		runners = append(runners, probeRunner{probe.Name, probe.Run, nil})
	}
	for _, cfg := range cfg.LogProbes {
		probe, err := logparse.New(cfg)
		if err != nil {
			return fmt.Errorf("probe %q: %w", cfg.Name, err)
		}
		runners = append(runners, probeRunner{cfg.Name, probe.Run, nil})
	}
	for _, cfgProbe := range cfg.CustomProbes {
		probe, err := extensions.NewProbe(cfgProbe, cfg.PluginPaths)
		if err != nil {
			return fmt.Errorf("probe %q: %w", cfgProbe.Name, err)
		}
		runners = append(runners, probeRunner{cfgProbe.Name, probe.Run, nil})
	}
	forkBatches, forkTargets, err := bindPerlForkBatches(cfg.perlForkBatches, runners)
	if err != nil {
		return err
	}
	forkSchedules := make([]*SmokeSchedule, len(forkBatches))
	for i, batch := range forkBatches {
		for j, target := range batch.targets {
			schedule, exists := cfg.SmokeSchedules[target.runner.name]
			if j == 0 && exists {
				copy := schedule
				forkSchedules[i] = &copy
			} else if (forkSchedules[i] != nil) != exists || (exists && *forkSchedules[i] != schedule) {
				return fmt.Errorf("Perl fork family %q has inconsistent schedules", batch.config.family)
			}
		}
		if schedule := forkSchedules[i]; schedule != nil && (schedule.Step != batch.config.step || schedule.Offset < 0 || schedule.Offset >= schedule.Step) {
			return fmt.Errorf("Perl fork family %q has an invalid schedule", batch.config.family)
		}
	}
	if schedule := cfg.SmokeSerialSchedule; schedule != nil {
		if schedule.Step <= 0 || schedule.Offset < 0 || schedule.Offset >= schedule.Step {
			return errors.New("invalid serial SmokePing schedule")
		}
		for _, runner := range runners {
			if runner.once == nil {
				return fmt.Errorf("probe %q does not support serial SmokePing scheduling", runner.name)
			}
		}
	}
	type endpoint struct {
		server   *http.Server
		listener net.Listener
	}
	var endpoints []endpoint
	defer func() {
		for _, ep := range endpoints {
			_ = ep.listener.Close()
		}
	}()
	emitters := make(map[string]func(message.Message) error)
	readiness := newReadinessTracker()
	checks := make(map[string]componentReadiness)
	whisperOutputs := make(map[string]*whisper.Output)
	rrdOutputs := make(map[string]*rrd.Output)
	smokeOutputs := make(map[string]*rrd.SmokeOutput)
	remoteSmokeOutputs := make(map[string]remoteSmokeOutput)
	var freshnessTargets []promoutput.SenderFreshnessTarget
	var freshnessAlerts []*smokeping.SenderFreshnessAlert
	var freshnessChecks []senderFreshnessCheck
	freshnessWake := make(chan struct{}, 1)
	var dashboard *web.Dashboard
	var layoutControl *layoutController
	var remoteAlertOutputs []*smokeping.AlertOutput
	var certificateAlertOutputs []*smokeping.AlertOutput
	certificateAlertByPath := make(map[string]*smokeping.AlertOutput, len(cfg.SmokeCertificateWatches))
	for _, watch := range cfg.SmokeCertificateWatches {
		source := smokeSourceID(watch.Path)
		if _, exists := certificateAlertByPath[watch.Path]; exists {
			return fmt.Errorf("duplicate certificate watch for target %q", watch.Path)
		}
		alertCfg, ok := cfg.SmokeRemoteAlerts[source]
		if !ok {
			return fmt.Errorf("certificate watch target %q has no configured alerts", watch.Path)
		}
		watchCopy := watch
		alertCfg.CertificateWatch = &watchCopy
		alertCfg.Target.CertificateWatch = &watchCopy
		stateSender := ""
		if cfg.SmokeSlave != nil {
			stateSender = cfg.SmokeSlave.SlaveName
			alertCfg.Sender = stateSender
			alertCfg.Webhooks = append([]smokeping.AlertWebhookConfig(nil), cfg.SmokeCertificateWebhooks...)
		}
		alertCfg.StateFile = smokeping.AlertStateFile(cfg.RuntimeDir, stateSender, watch.Path+"\x00certificate-watch")
		alert, err := smokeping.NewAlertOutput(ctx, alertCfg)
		if err != nil {
			return fmt.Errorf("certificate watch target %q alerts: %w", watch.Path, err)
		}
		certificateAlertByPath[watch.Path] = alert
		certificateAlertOutputs = append(certificateAlertOutputs, alert)
	}
	var customOutputs []pluginapi.Output
	defer func() {
		cancel()
		for i := len(customOutputs) - 1; i >= 0; i-- {
			if err := customOutputs[i].Close(); err != nil {
				result = errors.Join(result, fmt.Errorf("plugin output shutdown: %w", err))
			}
		}
	}()
	for name, cfgOutput := range cfg.CustomOutputs {
		output, err := extensions.NewOutput(ctx, cfgOutput, cfg.PluginPaths)
		if err != nil {
			return fmt.Errorf("output %q: %w", name, err)
		}
		customOutputs = append(customOutputs, output)
		emitters[name] = output.Emit
	}
	for name, wcfg := range cfg.Whisper {
		output, err := whisper.New(wcfg)
		if err != nil {
			return fmt.Errorf("whisper %q: %w", name, err)
		}
		emitters[name] = output.Emit
		whisperOutputs[name] = output
	}
	for name, rcfg := range cfg.RRD {
		output, err := rrd.New(ctx, rcfg)
		if err != nil {
			return fmt.Errorf("rrd %q: %w", name, err)
		}
		emitters[name] = output.Emit
		rrdOutputs[name] = output
	}
	for name, rcfg := range cfg.SmokeRRD {
		output, err := rrd.NewSmoke(ctx, rcfg)
		if err != nil {
			return fmt.Errorf("smokeping_rrd %q: %w", name, err)
		}
		emitters[name] = output.Emit
		smokeOutputs[name] = output
	}
	for name, rawCfg := range cfg.SmokeRawLogs {
		output, err := smokeping.NewRawLog(rawCfg)
		if err != nil {
			return fmt.Errorf("smokeping rawlog %q: %w", name, err)
		}
		emitters[name] = output.Emit
	}
	for name, alertCfg := range cfg.SmokeAlerts {
		diagnostics.configureAlert(name, &alertCfg)
		if maintenance != nil {
			if target, selected := maintenance.localAlerts[name]; selected {
				alertCfg.LocalMaintenance = true
				alertCfg.Maintenance = maintenance.plan
				alertCfg.StateFile = smokeping.LocalMaintenanceAlertStateFile(cfg.RuntimeDir, target)
			}
		}
		output, err := smokeping.NewAlertOutput(ctx, alertCfg)
		if err != nil {
			return fmt.Errorf("smokeping alerts %q: %w", name, err)
		}
		emitters[name] = output.Emit
		if alertCfg.LocalMaintenance {
			defer output.Close()
			remoteAlertOutputs = append(remoteAlertOutputs, output)
		}
	}
	var slave *smokeping.SlaveOutput
	if cfg.SmokeSenderSilenceAlert != nil && cfg.SmokeMaster == nil {
		return errors.New("sender silence alerts require a SmokePing receiver")
	}
	if cfg.SmokeSlave != nil {
		var err error
		slave, err = smokeping.NewSlaveOutput(ctx, *cfg.SmokeSlave)
		if err != nil {
			return fmt.Errorf("smokeping slave: %w", err)
		}
		if err := maintenance.bindSenderMaintenance(cfg, slave); err != nil {
			return fmt.Errorf("coordinated sender maintenance: %w", err)
		}
		defer maintenance.closeSenderMaintenance()
		emitters["smoke_slave"] = slave.Emit
	}
	if cfg.SmokeMaster != nil {
		if len(cfg.SmokeMaster.Senders) == 0 || len(cfg.SmokeMaster.Senders) > 64 {
			return errors.New("SmokePing master requires 1-64 senders")
		}
		var masterConfigs []smokeping.MasterConfig
		secretFiles := make(map[string]map[string][]byte)
		targetLabels := make(map[string]string, len(cfg.Targets))
		targetFriendlyNames := make(map[string]string, len(cfg.Targets))
		for _, target := range cfg.Targets {
			targetLabels[target.Source] = target.Name
			targetFriendlyNames[target.Source] = target.FriendlyName
		}
		for _, sender := range cfg.SmokeMaster.Senders {
			sender := sender
			masterCfg := smokeping.MasterConfig{SlaveName: sender.Name, SecretFile: sender.SecretFile, AllowProtocol2HTTP: cfg.SmokeMaster.AllowProtocol2HTTP,
				JournalFile: filepath.Join(cfg.RuntimeDir, "ashtray-smokeping-master-"+sender.Name+".journal"),
				Targets:     make(map[string]*rrd.SmokeOutput), Pings: make(map[string]int), ProbeConfigs: make(map[string]*smokeping.SenderProbeConfig),
				RawLogs: make(map[string]*smokeping.RawLog), PerlExport: perlSenderExports[sender.Name]}
			targetSources := make(map[string]string)
			targetFreshness := make(map[string]*smokeping.SenderFreshness)
			remoteAlerts := make(map[string]*smokeping.AlertOutput)
			displayed := make(map[string]int64)
			masterCfg.OnAccepted = func(path string, timestamp int64) {
				if freshness := targetFreshness[path]; freshness != nil {
					if freshness.Observe(time.Unix(timestamp, 0), time.Now()) && cfg.SmokeSenderSilenceAlert != nil {
						select {
						case freshnessWake <- struct{}{}:
						default:
						}
					}
				}
			}
			if publicStatus != nil {
				masterCfg.OnAcceptedData = func(path string, timestamp int64, values []string) {
					source := targetSources[path]
					publicStatus.observeRemote(source, sender.Name, cfg.SmokeTargets[source].Host, timestamp, values)
				}
			}
			masterCfg.OnPersistence = func(path string, err error) {
				readiness.observeCheck("smokeping_master:"+sender.Name+":"+path, err)
				if err != nil {
					publicStatus.markUnknown(targetSources[path], sender.Name)
				}
			}
			masterCfg.DurableUpdate = func(path string, timestamp int64, values []string) error {
				source := targetSources[path]
				target := cfg.SmokeTargets[source]
				if alert := remoteAlerts[path]; alert != nil {
					msg, err := smokeping.RemoteAlertMessage(source+"~"+sender.Name, target.Host, timestamp, values)
					if err == nil {
						err = alert.Emit(msg)
					}
					if err != nil {
						return fmt.Errorf("remote alert: %w", err)
					}
				}
				if err := emitRemoteLive(dashboard, displayed, source+"~"+sender.Name, target.Host, timestamp, values); err != nil {
					// Unknown remote loss cannot be displayed. It must not
					// block durable alert state or receiver acknowledgement.
					logging.Printf("ashtray.smokeping.master", "WARNING", "sender %q target %q live display: %v", sender.Name, path, err)
				}
				return nil
			}
			if maintenance != nil && maintenance.receiverCoord != nil {
				// This narrow receiver mode has no alerts or live-output
				// callbacks; its unknown gap markers must remain journal-only.
				masterCfg.DurableUpdate = nil
			}
			if sender.SecretsFile != "" {
				secrets, ok := secretFiles[sender.SecretsFile]
				if !ok {
					var err error
					secrets, err = smokeping.ReadMasterSecrets(sender.SecretsFile)
					if err != nil {
						return fmt.Errorf("smokeping master secrets: %w", err)
					}
					secretFiles[sender.SecretsFile] = secrets
				}
				masterCfg.Secret = secrets[sender.Name]
				if masterCfg.Secret == nil {
					return fmt.Errorf("smokeping master secret missing for sender %q", sender.Name)
				}
			}
			for source, target := range cfg.SmokeTargets {
				if cfg.SmokeHasSlaveAssignments && !smokeping.SenderAssigned(cfg.SmokeTargetSlaves[source], sender.Name) {
					continue
				}
				store, ok := cfg.SmokeRRD["rrd_"+source]
				if !ok || !strings.HasSuffix(store.Filename, ".rrd") {
					return fmt.Errorf("SmokePing master target %q has no matching RRD", target.Path)
				}
				filename := strings.NewReplacer("{{", "{", "}}", "}").Replace(strings.TrimSuffix(store.Filename, ".rrd"))
				store.Filename = filename + "~" + sender.Name + ".rrd"
				output, err := rrd.NewSmoke(ctx, store)
				if err != nil {
					return fmt.Errorf("SmokePing master target %q: %w", target.Path, err)
				}
				masterCfg.Targets[target.Path], masterCfg.Pings[target.Path] = output, target.Pings
				checks["smokeping_master:"+sender.Name+":"+target.Path] = componentReadiness{
					State: "unknown", Reason: "No receiver persistence attempt observed.",
				}
				if rawCfg, ok := cfg.SmokeRemoteRawLogs[source]; ok {
					rawCfg.Base = strings.TrimSuffix(store.Filename, ".rrd")
					rawCfg.Source = source + "~" + sender.Name
					rawlog, err := smokeping.NewRawLog(rawCfg)
					if err != nil {
						return fmt.Errorf("SmokePing sender %q target %q rawlog: %w", sender.Name, target.Path, err)
					}
					masterCfg.RawLogs[target.Path] = rawlog
				}
				masterCfg.ProbeConfigs[target.Path] = smokeSenderProbeConfig(cfg, source, sender.Name)
				targetSources[target.Path] = source
				freshness, err := senderFreshness(cfg, source, sender.Name, time.Now())
				if err != nil {
					return err
				}
				targetFreshness[target.Path] = freshness
				if maintenance != nil && maintenance.receiverCoord != nil {
					window := maintenance.receiverCoord.config
					if err := freshness.SetMaintenanceWindow(window.Start, window.End); err != nil {
						return err
					}
				}
				freshnessTargets = append(freshnessTargets, promoutput.SenderFreshnessTarget{Sender: sender.Name, Target: target.Path, Freshness: freshness})
				freshnessState := smokeping.SenderFreshnessAlertStateFile(cfg.RuntimeDir, sender.Name, target.Path)
				if cfg.SmokeSenderSilenceAlert != nil {
					alertCfg := *cfg.SmokeSenderSilenceAlert
					alertCfg.Sender, alertCfg.Target, alertCfg.StateFile = sender.Name, target.Path, freshnessState
					alert, err := smokeping.NewSenderFreshnessAlert(ctx, freshness, alertCfg)
					if err != nil {
						return fmt.Errorf("SmokePing sender %q target %q freshness alert: %w", sender.Name, target.Path, err)
					}
					freshnessAlerts = append(freshnessAlerts, alert)
					freshnessChecks = append(freshnessChecks, senderFreshnessCheck{sender: sender.Name, target: target.Path, check: alert.Check})
				} else if _, err := os.Lstat(freshnessState); err == nil {
					return fmt.Errorf("SmokePing sender %q target %q: durable freshness alert state exists for disabled alerts; restore alerts or explicitly archive state", sender.Name, target.Path)
				} else if !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("SmokePing sender %q target %q freshness alert state: %w", sender.Name, target.Path, err)
				}
				stateFile := smokeping.AlertStateFile(cfg.RuntimeDir, sender.Name, target.Path)
				if alertCfg, ok := cfg.SmokeRemoteAlerts[source]; ok {
					alertCfg.Sender = sender.Name
					alertCfg.StateFile = stateFile
					alertCfg.Maintenance = maintenance.remoteAlertPlan(sender.Name, target.Path)
					alert, err := smokeping.NewAlertOutput(ctx, alertCfg)
					if err != nil {
						return fmt.Errorf("SmokePing sender %q target %q alerts: %w", sender.Name, target.Path, err)
					}
					defer alert.Close()
					remoteAlerts[target.Path] = alert
					remoteAlertOutputs = append(remoteAlertOutputs, alert)
				} else if _, err := os.Lstat(stateFile); err == nil {
					return fmt.Errorf("SmokePing sender %q target %q: durable alert state exists for disabled alerts; restore alerts or explicitly archive state", sender.Name, target.Path)
				} else if !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("SmokePing sender %q target %q alert state: %w", sender.Name, target.Path, err)
				}
				label := sender.DisplayName
				if label == "" {
					label = sender.Name
				}
				remoteSmokeOutputs[source+"~"+sender.Name] = remoteSmokeOutput{filename: store.Filename, source: source, sender: label, location: sender.Location, store: output, freshness: freshness}
				remoteSource := source + "~" + sender.Name
				name := targetLabels[source] + " [" + label + "]"
				color := ""
				if sender.Color != "" {
					color = "#" + sender.Color
				}
				cfg.Targets = append(cfg.Targets, web.Target{Source: remoteSource, Host: target.Host, Name: name, FriendlyName: targetFriendlyNames[source], Color: color, Groups: []string{"targets"}})
				cfg.GroupPlots = append(cfg.GroupPlots, web.GroupPlot{Source: remoteSource, Name: "targets", DisplayName: name, Field: "median", Presentation: &web.GraphPresentation{FormatY: "ms"}})
			}
			masterConfigs = append(masterConfigs, masterCfg)
		}
		master, err := smokeping.NewMasterGroup(masterConfigs)
		if err != nil {
			return fmt.Errorf("smokeping master: %w", err)
		}
		if maintenance != nil && maintenance.receiverCoord != nil {
			path := receiverMaintenanceStatePath(cfg)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				return err
			}
			if err := master.EnableMaintenance(path, maintenance.receiverCoord.config); err != nil {
				return fmt.Errorf("coordinated receiver maintenance: %w", err)
			}
			defer func() {
				if err := master.CloseMaintenance(); err != nil {
					result = errors.Join(result, fmt.Errorf("coordinated receiver maintenance shutdown: %w", err))
				}
			}()
		}
		masterListener, err := net.Listen("tcp", cfg.SmokeMaster.Listen)
		if err != nil {
			return fmt.Errorf("smokeping master listen: %w", err)
		}
		if cfg.SmokeMaster.TLS != nil {
			masterListener = tls.NewListener(masterListener, cfg.SmokeMaster.TLS)
		}
		endpoints = append(endpoints, endpoint{&http.Server{Handler: master, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 60 * time.Second}, masterListener})
	}
	var sockets []*zeromq.Output
	defer func() {
		for _, socket := range sockets {
			if err := socket.Close(); err != nil {
				result = errors.Join(result, fmt.Errorf("zeromq shutdown: %w", err))
			}
		}
	}()
	for name, zcfg := range cfg.ZeroMQ {
		output, err := zeromq.New(ctx, zcfg)
		if err != nil {
			return fmt.Errorf("zeromq %q: %w", name, err)
		}
		sockets = append(sockets, output)
		emitters[name] = output.Emit
	}
	for name, output := range cfg.Graphite {
		emitters[name] = output.Emit
	}
	if cfg.DashboardOutput != "" {
		if listener == nil {
			return errors.New("dashboard listener is required")
		}
		if err := registerArchivedSmokeSenders(ctx, &cfg, remoteSmokeOutputs); err != nil {
			return err
		}
		var err error
		dashboard, err = web.NewDashboard(cfg.Limit)
		if err != nil {
			return err
		}
		if err := dashboard.ConfigureTypeLimits(cfg.HistoryLimits); err != nil {
			return err
		}
		dashboard.ConfigureTargets(cfg.Targets)
		dashboard.ConfigureGroupPlots(cfg.GroupPlots)
		dashboard.ConfigureLegacyGraphs(cfg.LegacyGraphs)
		dashboard.ConfigureTargetTree(cfg.TargetTree)
		dashboard.ConfigureTargetSearch(cfg.TargetSearchLiteral)
		dashboard.ConfigureLayout(cfg.Layout)
		dashboard.ConfigureTimingDiagnostics(timingDiagnostics != nil)
		dashboard.ConfigurePublicStatus(publicStatus != nil)
		if publicStatus != nil {
			dashboard.ConfigureStatusSummary(func() web.PublicStatusPage {
				return publicStatus.statusSnapshot(maintenance, time.Now())
			})
		}
		dashboard.ConfigureOperationalPages(diagnostics != nil, maintenance != nil)
		configureHistory(dashboard, cfg, whisperOutputs, rrdOutputs, smokeOutputs, remoteSmokeOutputs)
		dashboard.ConfigureSmokeChartHeading(cfg.SmokeChartsMenu, cfg.SmokeChartsTitle)
		if err := dashboard.ConfigureSmokeCharts(cfg.SmokeCharts); err != nil {
			return fmt.Errorf("native charts: %w", err)
		}
		if err := dashboard.ConfigureSmokeComparisons(cfg.SmokeComparisons); err != nil {
			return fmt.Errorf("native comparisons: %w", err)
		}
		if err := dashboard.ConfigureSmokeDualStackComparisons(cfg.SmokeDualStackComparisons); err != nil {
			return fmt.Errorf("native dual-stack comparisons: %w", err)
		}
		if err := restoreSmokeChartHistory(ctx, dashboard, cfg, smokeOutputs, remoteSmokeOutputs); err != nil {
			return err
		}
		emitters[cfg.DashboardOutput] = dashboard.Emit
		layoutControl = &layoutController{dashboard: dashboard, reloader: cfg.layoutReload}
		handler := layoutControl.handler()
		if timingDiagnostics != nil {
			handler = timingDiagnostics.Handler(handler)
		}
		handler = auth.Protect(handler)
		if diagnostics != nil {
			handler, err = web.WithIncidentTraceHistory(handler, auth, diagnostics.settings.Vantage, diagnostics.manager)
			if err != nil {
				return fmt.Errorf("incident history: %w", err)
			}
		}
		handler = smokeDynamicAddressHandler(handler, cfg)
		if maintenance != nil {
			handler = WithMaintenanceStatus(handler, auth, maintenance)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/ui/", web.ViewAssets)
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte("ok\n"))
			}
		})
		mux.Handle("/readyz", auth.Protect(readiness.handler()))
		if publicStatus != nil {
			mux.Handle("/status", web.NewPublicStatusHandler(func(ctx context.Context) (web.PublicStatusPage, error) {
				return publicStatus.snapshot(ctx, dashboard, maintenance)
			}))
		}
		mux.Handle("/", handler)
		endpoints = append(endpoints, endpoint{&http.Server{Handler: web.WithReferrerPolicy(mux), ReadHeaderTimeout: 10 * time.Second}, listener})
	}
	startMetrics := func(name, address string, routed bool) error {
		output := promoutput.New()
		if err := output.ConfigureSenderFreshness(freshnessTargets); err != nil {
			return fmt.Errorf("prometheus %q sender freshness: %w", name, err)
		}
		if !routed && dashboard != nil {
			paths := make(map[string]string, len(cfg.SmokeTargets))
			for source, target := range cfg.SmokeTargets {
				paths[source] = target.Path
			}
			if err := output.RegisterCollector(web.NewDashboardCollector(dashboard, paths)); err != nil {
				return fmt.Errorf("prometheus %q dashboard: %w", name, err)
			}
		}
		if !routed {
			if err := output.RegisterCollector(newDashboardStatusCollector(readiness, maintenance)); err != nil {
				return fmt.Errorf("prometheus %q status: %w", name, err)
			}
		}
		promListener, err := net.Listen("tcp", address)
		if err != nil {
			for _, ep := range endpoints {
				_ = ep.listener.Close()
			}
			return fmt.Errorf("prometheus %q: %w", name, err)
		}
		if cfg.MetricsTLS != nil {
			promListener = tls.NewListener(promListener, cfg.MetricsTLS)
		}
		if routed {
			emitters[name] = output.Emit
		}
		endpoints = append(endpoints, endpoint{&http.Server{Handler: metricsAuth.ProtectMetrics(output.Handler()), ReadHeaderTimeout: 10 * time.Second}, promListener})
		return nil
	}
	for name, port := range cfg.Prometheus {
		if err := startMetrics(name, net.JoinHostPort("", strconv.Itoa(port)), true); err != nil {
			return err
		}
	}
	if cfg.MetricsListen != "" {
		if dashboard == nil {
			return errors.New("dashboard metrics listener requires an enabled dashboard")
		}
		if err := startMetrics("dashboard", cfg.MetricsListen, false); err != nil {
			return err
		}
	}
	prepareProbe := func(name string) error {
		if target, ok := cfg.SmokeTargets[name]; ok {
			for _, output := range cfg.ProbeOutputs[name] {
				store := smokeOutputs[output]
				if store == nil {
					continue
				}
				rcfg := cfg.SmokeRRD[output]
				filename, err := timeseries.Filename(rcfg.Filename, "", message.Message{Type: "fping", Source: name}, map[string]any{"host": target.Host})
				if err == nil {
					var last int64
					var exists bool
					last, exists, err = store.LastUpdate(ctx, filename)
					if err == nil && exists {
						err = waitAfterSmokeTimestamp(ctx, last)
					}
				}
				if err != nil {
					return fmt.Errorf("output %q startup: %w", output, err)
				}
			}
		}
		if slave != nil {
			for _, output := range cfg.ProbeOutputs[name] {
				if output == "smoke_slave" {
					if last, ok := slave.LastTimestamp(name); ok {
						if err := waitAfterSmokeTimestamp(ctx, last); err != nil {
							return fmt.Errorf("sender startup: %w", err)
						}
					}
				}
			}
		}
		return nil
	}
	emitProbe := func(name string, msg message.Message) error {
		outputs := cfg.ProbeOutputs[name]
		if maintenance != nil && len(maintenance.localAlerts) != 0 {
			for i, output := range outputs {
				if _, selected := maintenance.localAlerts[output]; selected && i != 0 {
					outputs = append([]string(nil), outputs...)
					copy(outputs[1:i+1], outputs[:i])
					outputs[0] = output
					break
				}
			}
		}
		if err := emitConfiguredOutputs(name, outputs, msg, emitters, readiness); err != nil {
			publicStatus.markUnknown(name, "")
			return err
		}
		publicStatus.observe(name, "", msg)
		return nil
	}
	for _, probe := range runners {
		if schedule, ok := cfg.SmokeSchedules[probe.name]; ok && (schedule.Step <= 0 || schedule.Offset < 0 || schedule.Offset >= schedule.Step) {
			return fmt.Errorf("probe %q has an invalid SmokePing schedule", probe.name)
		}
		if _, native := cfg.SmokeTargets[probe.name]; native && len(cfg.ProbeOutputs[probe.name]) == 0 {
			for _, ep := range endpoints {
				_ = ep.listener.Close()
			}
			return fmt.Errorf("probe %q has no outputs", probe.name)
		}
		for _, output := range cfg.ProbeOutputs[probe.name] {
			if emitters[output] == nil {
				for _, ep := range endpoints {
					_ = ep.listener.Close()
				}
				return fmt.Errorf("probe %q: missing output %q", probe.name, output)
			}
		}
	}
	zmqConnect := make(map[string]bool, len(cfg.ZeroMQ))
	for name, output := range cfg.ZeroMQ {
		zmqConnect[name] = output.Connect != ""
	}
	activeRoutes := make(map[string][]string, len(runners))
	for _, runner := range runners {
		activeRoutes[runner.name] = cfg.ProbeOutputs[runner.name]
	}
	readiness.configure(activeRoutes, checks, configuredReceiverReadiness(zmqConnect, slave != nil))
	errs := make(chan error, len(runners)+len(endpoints)+len(certificateAlertByPath)+2)
	var wg sync.WaitGroup
	if diagnostics != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			diagnostics.run(ctx)
		}()
	}
	for _, alert := range freshnessAlerts {
		wg.Add(1)
		go func(alert *smokeping.SenderFreshnessAlert) {
			defer wg.Done()
			alert.RunDelivery(ctx)
		}(alert)
	}
	if len(freshnessChecks) != 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := runSenderFreshnessChecks(ctx, freshnessChecks, time.Second, freshnessWake); err != nil && !errors.Is(err, context.Canceled) {
				errs <- err
			}
		}()
	}
	for _, alert := range remoteAlertOutputs {
		wg.Add(1)
		go func(alert *smokeping.AlertOutput) {
			defer wg.Done()
			alert.RunDelivery(ctx)
		}(alert)
	}
	for _, alert := range certificateAlertOutputs {
		wg.Add(1)
		go func(alert *smokeping.AlertOutput) {
			defer wg.Done()
			alert.RunDelivery(ctx)
		}(alert)
	}
	if len(certificateAlertByPath) != 0 {
		slots := make(chan struct{}, 8)
		for _, watch := range cfg.SmokeCertificateWatches {
			output := certificateAlertByPath[watch.Path]
			if output == nil {
				continue
			}
			watch, output := watch, output
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := runCertificateWatch(ctx, watch, output, slots); err != nil && !errors.Is(err, context.Canceled) {
					errs <- fmt.Errorf("certificate watch target %q: %w", watch.Path, err)
				}
			}()
		}
	}
	if slave != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := slave.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				errs <- fmt.Errorf("smokeping slave: %w", err)
			}
		}()
	}
	for _, ep := range endpoints {
		ep := ep
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := ep.server.Serve(ep.listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errs <- fmt.Errorf("HTTP server: %w", err)
			}
		}()
	}
	if schedule := cfg.SmokeSerialSchedule; schedule != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := runSerialSmokeProbesWithBatches(maintenance.WithSerialForkGate(ctx), *schedule, runners, forkBatches, prepareProbe, emitProbe)
			if err != nil && !errors.Is(err, context.Canceled) {
				errs <- fmt.Errorf("serial SmokePing probes: %w", err)
			} else if err == nil && ctx.Err() == nil {
				errs <- errors.New("serial SmokePing probes stopped unexpectedly")
			}
		}()
	}
	if cfg.SmokeSerialSchedule == nil {
		for i, batch := range forkBatches {
			batch, schedule := batch, forkSchedules[i]
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := runConcurrentPerlForkBatch(maintenance.WithSerialForkGate(ctx), batch, schedule, prepareProbe, emitProbe); err != nil && !errors.Is(err, context.Canceled) {
					errs <- fmt.Errorf("Perl fork family %q: %w", batch.config.family, err)
				} else if err == nil && ctx.Err() == nil {
					errs <- fmt.Errorf("Perl fork family %q stopped unexpectedly", batch.config.family)
				}
			}()
		}
	}
	for _, probe := range runners {
		if cfg.SmokeSerialSchedule != nil {
			break
		}
		if forkTargets[probe.name] {
			continue
		}
		probe := probe
		wg.Add(1)
		go func() {
			defer wg.Done()
			if schedule, ok := cfg.SmokeSchedules[probe.name]; ok {
				timer := time.NewTimer(smokeScheduleDelay(time.Now(), schedule))
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			if err := prepareProbe(probe.name); err != nil {
				if !errors.Is(err, context.Canceled) {
					errs <- fmt.Errorf("probe %q: %w", probe.name, err)
				}
				return
			}
			emit := func(msg message.Message) error {
				return emitProbe(probe.name, msg)
			}
			probeCtx := ctx
			if schedule, ok := cfg.SmokeSchedules[probe.name]; ok {
				probeCtx = probeutil.WithSmokeSchedule(ctx, schedule.Step, schedule.Offset)
			}
			if reloadEnabled {
				if _, ok := (*reloadIntervals.Load())[probe.name]; ok {
					probeCtx = probeutil.WithIntervalSource(probeCtx, func() time.Duration {
						return (*reloadIntervals.Load())[probe.name]
					})
				}
			}
			probeCtx = maintenance.WithTimedGate(probeCtx, probe.name)
			if err := probe.run(probeCtx, emit); err != nil && !errors.Is(err, context.Canceled) {
				errs <- fmt.Errorf("probe %q: %w", probe.name, err)
			} else if err == nil && ctx.Err() == nil {
				errs <- fmt.Errorf("probe %q stopped unexpectedly", probe.name)
			}
		}()
	}
	readiness.setStatus("ready")
	if ready != nil {
		ready()
	}
running:
	for {
		select {
		case result = <-errs:
			break running
		case <-ctx.Done():
			break running
		case _, ok := <-reload:
			if !ok {
				reload = nil
				continue
			}
			if ctx.Err() != nil {
				break running
			}
			candidate, err := load()
			var intervals map[string]time.Duration
			if err == nil {
				intervals, err = validateReload(cfg, candidate)
				if err != nil && handover != nil {
					if handoverErr := handover(ctx, candidate); handoverErr == nil {
						select {
						case result = <-errs:
						default:
						}
						break running
					} else {
						err = handoverErr
					}
				}
			}
			if err == nil && layoutControl != nil {
				err = layoutControl.replaceConfig(ctx, cfg, &candidate)
			}
			if err == nil && layoutControl == nil {
				err = ctx.Err()
			}
			if err != nil {
				logging.Printf("ashtray", "WARNING", "configuration reload rejected: %v", err)
			} else {
				reloadIntervals.Store(&intervals)
				cfg.reloadSource = candidate.reloadSource
				logging.Printf("ashtray", "INFO", "configuration reloaded")
				if applied != nil {
					applied(ctx, candidate)
				}
			}
		}
	}
	readiness.setStatus("stopping")
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	for _, ep := range endpoints {
		if err := shutdownHTTPServer(shutdownCtx, ep.server); err != nil {
			result = errors.Join(result, err)
		}
	}
	wg.Wait()
	return result
}

func emitRemoteLive(dashboard *web.Dashboard, displayed map[string]int64, source, host string, timestamp int64, values []string) error {
	if dashboard == nil || timestamp <= displayed[source] {
		return nil
	}
	msg, err := smokeping.LiveMessage(source, host, timestamp, values)
	if err == nil {
		err = dashboard.Emit(msg)
	}
	if err == nil {
		displayed[source] = timestamp
	}
	return err
}
