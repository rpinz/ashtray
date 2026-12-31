package app

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	probeutil "github.com/rpinz/ashtray/internal/probe"
	"github.com/rpinz/ashtray/internal/smokeping"
)

// MaintenancePause is an immutable operator-local schedule for local probe
// pauses or constrained local/receiver webhook suppression. It does not stop
// in-flight work or control an independent sender. Methods are concurrency-safe.
// Validation covers out-of-gate startup for selected probes only; the app may
// also run preflight checks and independent work for other, unselected probes.
type MaintenancePause struct {
	plan          *smokeping.MaintenancePlan
	sender        string
	targets       map[string]string // local runner name -> native target path
	remote        map[maintenanceRemoteKey]bool
	localAlerts   map[string]string // alert output name -> native target path
	now           func() time.Time
	senderCoord   *senderMaintenanceCoordination
	senderRoots   *x509.CertPool
	receiverCoord *receiverMaintenanceCoordination
}

// LoadLocalMaintenancePauseFromEnvironment reads the explicitly selected
// operator-local schedule, or returns nil when not configured. It performs no
// probing or network activity and may be used for configuration checks.
func LoadLocalMaintenancePauseFromEnvironment(cfg Config) (*MaintenancePause, error) {
	path, set := os.LookupEnv("ASHTRAY_MAINTENANCE_FILE")
	if !set {
		if (cfg.SmokeSlave != nil && os.Getenv("ASHTRAY_COORDINATED_SENDER_MAINTENANCE") == "1") ||
			(cfg.SmokeMaster != nil && os.Getenv("ASHTRAY_COORDINATED_RECEIVER_MAINTENANCE") == "1") {
			return nil, errors.New("coordinated maintenance requires ASHTRAY_MAINTENANCE_FILE")
		}
		if err := validateLocalMaintenanceCheckpoints(cfg, nil); err != nil {
			return nil, err
		}
		if err := validateSenderMaintenanceCheckpoint(cfg, nil); err != nil {
			return nil, err
		}
		if err := validateReceiverMaintenanceCheckpoint(cfg, nil); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if path == "" || !filepath.IsAbs(path) {
		return nil, errors.New("ASHTRAY_MAINTENANCE_FILE must be an absolute path")
	}
	if _, set := os.LookupEnv("ASHTRAY_INCIDENT_TRACE_CONFIG"); set {
		return nil, errors.New("maintenance cannot be combined with incident tracing")
	}
	if _, set := os.LookupEnv("ASHTRAY_INCIDENT_TRACE_VANTAGE"); set {
		return nil, errors.New("maintenance cannot be combined with incident tracing")
	}
	if cfg.SmokeSlave == nil {
		if err := validateSenderMaintenanceCheckpoint(cfg, nil); err != nil {
			return nil, err
		}
	}
	if cfg.SmokeMaster == nil {
		if err := validateReceiverMaintenanceCheckpoint(cfg, nil); err != nil {
			return nil, err
		}
	}
	if cfg.SmokeMaster != nil && cfg.SmokeSlave == nil {
		if os.Getenv("ASHTRAY_COORDINATED_RECEIVER_MAINTENANCE") == "1" {
			plan, err := loadCoordinatedReceiverMaintenance(path, cfg)
			if err == nil {
				err = validateLocalMaintenanceCheckpoints(cfg, plan)
			}
			return plan, err
		}
		if err := validateReceiverMaintenanceCheckpoint(cfg, nil); err != nil {
			return nil, err
		}
		plan, err := loadRemoteMaintenanceSuppression(path, cfg)
		if err == nil {
			err = validateLocalMaintenanceCheckpoints(cfg, plan)
		}
		return plan, err
	}
	if cfg.SmokeSlave != nil && cfg.SmokeMaster == nil {
		if err := validateLocalMaintenanceCheckpoints(cfg, nil); err != nil {
			return nil, err
		}
		return loadCoordinatedSenderMaintenance(path, cfg)
	}
	if cfg.SmokeMaster != nil || cfg.SmokeSlave != nil {
		return nil, errors.New("maintenance is unsupported in distributed mode")
	}
	plan, err := loadStandaloneMaintenance(path, cfg)
	if err == nil {
		err = validateLocalMaintenanceCheckpoints(cfg, plan)
	}
	return plan, err
}

// LoadLocalMaintenancePause loads an operator-local protected schedule. The
// caller must provide the trusted identity of this process: empty for a
// receiver/standalone instance, or the actual local sender name for a sender.
// Do not derive it from a received measurement or an untrusted assignment.
// A receiver must not specify remote sender names to pause their probes.
//
// The initial implementation only supports standalone local probes
// without alerts, requires explicit targets, and rejects sender selectors,
// notification suppression, wildcard scopes, independent certificate watches,
// preflight subprocess/network probes, and non-native or remotely executed
// probes. TCPPing and NFSping calibrate before their timed gate and are rejected
// in every scheduling mode. IRTT has a preflight version subprocess and SSH
// with InitHost has a network preflight, so both cases are also rejected.
// Distributed sender pause is rejected until receiver-side gap reconciliation
// is available; sender-side skipping cannot inform or control the receiver.
func LoadLocalMaintenancePause(path string, cfg Config, localSender string) (*MaintenancePause, error) {
	file, err := openMaintenanceScheduleFile(path)
	if err != nil {
		return nil, fmt.Errorf("open local maintenance pause: %w", err)
	}
	defer file.Close()
	data, err := readProtectedMaintenanceSchedule(file)
	if err != nil {
		return nil, err
	}
	return DecodeLocalMaintenancePause(bytes.NewReader(data), cfg, localSender)
}

// DecodeLocalMaintenancePause is the reader form of LoadLocalMaintenancePause;
// callers accepting an untrusted file must instead use the protected loader.
func DecodeLocalMaintenancePause(reader io.Reader, cfg Config, localSender string) (*MaintenancePause, error) {
	if reader == nil {
		return nil, errors.New("maintenance schedule reader is nil")
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxMaintenanceScheduleBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read maintenance pause: %w", err)
	}
	if len(data) > maxMaintenanceScheduleBytes {
		return nil, errors.New("maintenance pause schedule exceeds size limit")
	}
	if err := rejectDuplicateMaintenanceJSONKeys(data); err != nil {
		return nil, fmt.Errorf("parse maintenance pause: %w", err)
	}
	config, err := parseMaintenanceScheduleJSON(data)
	if err != nil {
		return nil, err
	}
	if cfg.SmokeSlave != nil && (localSender == "" || cfg.SmokeSlave.SlaveName != localSender) {
		return nil, errors.New("local maintenance sender does not match local sender configuration")
	}
	if localSender != "" && cfg.SmokeSlave == nil {
		return nil, errors.New("local maintenance sender requires configured local sender ownership")
	}
	if len(config.Windows) == 0 && (cfg.SmokeMaster != nil || cfg.SmokeSlave != nil) {
		return nil, errors.New("distributed measurement pause requires receiver-side gap reconciliation")
	}
	localProbes, startupActivity := localMaintenanceProbeCounts(cfg)
	targets := make(map[string]string)
	paths := make(map[string]string)
	for source, target := range cfg.SmokeTargets {
		if target.Path == "" {
			continue
		}
		if _, exists := paths[target.Path]; exists {
			return nil, fmt.Errorf("ambiguous maintenance target %q", target.Path)
		}
		paths[target.Path] = source
	}
	for _, window := range config.Windows {
		if window.Action != smokeping.MaintenancePauseMeasurements {
			return nil, fmt.Errorf("maintenance window %q: only pause-measurements is supported", window.ID)
		}
		if len(window.Targets) == 0 {
			return nil, fmt.Errorf("maintenance window %q requires explicit local targets", window.ID)
		}
		if (localSender == "" && len(window.Senders) != 0) ||
			(localSender != "" && (len(window.Senders) != 1 || window.Senders[0] != localSender)) {
			return nil, fmt.Errorf("maintenance window %q must select only the local sender", window.ID)
		}
		for _, path := range window.Targets {
			source, exists := paths[path]
			if !exists {
				return nil, fmt.Errorf("maintenance window %q references unknown target %q", window.ID, path)
			}
			if source != smokeSourceID(path) {
				return nil, fmt.Errorf("maintenance target %q is not a native SmokePing probe", path)
			}
			if localProbes[source] != 1 {
				return nil, fmt.Errorf("maintenance target %q must have exactly one locally executing probe", path)
			}
			if reason := startupActivity[source]; reason != "" {
				return nil, fmt.Errorf("maintenance target %q has out-of-gate startup activity: %s", path, reason)
			}
			if cfg.SmokeMaster != nil {
				return nil, fmt.Errorf("maintenance target %q cannot run with a receiver until sender freshness and gap behavior are coordinated", path)
			}
			if localSender != "" {
				assigned, exists := cfg.SmokeSlave.Targets[source]
				if !exists || assigned.Path != path {
					return nil, fmt.Errorf("maintenance target %q is not owned by the configured local sender", path)
				}
			}
			if _, exists := cfg.SmokeRemoteAlerts[source]; exists {
				return nil, fmt.Errorf("maintenance target %q has alert detectors, which cannot safely span a paused gap", path)
			}
			for _, alert := range cfg.SmokeAlerts {
				if alert.Target.Path == path {
					return nil, fmt.Errorf("maintenance target %q has local alert detectors, which cannot safely span a paused gap", path)
				}
			}
			if len(cfg.ProbeOutputs[source]) == 0 {
				return nil, fmt.Errorf("maintenance target %q has no configured local output routing", path)
			}
			if localSender != "" {
				return nil, fmt.Errorf("maintenance target %q cannot pause a distributed sender without receiver-side gap reconciliation", path)
			}
			for _, output := range cfg.ProbeOutputs[source] {
				switch {
				case output == "vodka":
				case cfg.SmokeRRD[output].Filename != "":
				case cfg.SmokeRawLogs[output].Base != "":
				default:
					return nil, fmt.Errorf("maintenance target %q has unsupported local output %q", path, output)
				}
			}
			for _, watch := range cfg.SmokeCertificateWatches {
				if watch.Path == path {
					return nil, fmt.Errorf("maintenance target %q has an independent certificate watch", path)
				}
			}
			targets[source] = path
		}
	}
	enabled := config.Enabled
	if !enabled && len(config.Windows) == 0 {
		return &MaintenancePause{targets: targets, sender: localSender, now: time.Now}, nil
	}
	// Validate disabled windows too, so activation cannot silently enable an
	// invalid configuration.
	plan, err := smokeping.NewMaintenancePlan(smokeping.MaintenanceConfig{Enabled: true, Windows: config.Windows})
	if err != nil {
		return nil, fmt.Errorf("validate local maintenance pause: %w", err)
	}
	if !enabled {
		plan = nil
	}
	return &MaintenancePause{plan: plan, sender: localSender, targets: targets, now: time.Now}, nil
}

// DecisionAt reports maintenance only for validated locally executed runners.
// The window is evaluated at cycle start; existing probes are not interrupted.
func (pause *MaintenancePause) DecisionAt(source string, at time.Time) smokeping.MaintenanceDecision {
	if pause == nil || pause.plan == nil {
		return smokeping.MaintenanceDecision{}
	}
	path, exists := pause.targets[source]
	if !exists {
		return smokeping.MaintenanceDecision{}
	}
	return pause.plan.DecisionAt(path, pause.sender, at)
}

// WithSerialForkGate installs the per-target gate consumed by serial and fork
// runners. The caller must pass the returned context into those runners.
func (pause *MaintenancePause) WithSerialForkGate(ctx context.Context) context.Context {
	if pause == nil || pause.plan == nil {
		return ctx
	}
	return withMaintenanceProbeGate(ctx, func(ctx context.Context, source string) error {
		return pause.cycle(ctx, source)
	})
}

// WithTimedGate installs the gate for exactly one locally owned timed runner.
// Unknown sources remain unaffected.
func (pause *MaintenancePause) WithTimedGate(ctx context.Context, source string) context.Context {
	if pause == nil || pause.plan == nil {
		return ctx
	}
	if _, exists := pause.targets[source]; !exists {
		return ctx
	}
	return probeutil.WithCycleGate(ctx, func(ctx context.Context) error {
		return pause.cycle(ctx, source)
	})
}

func (pause *MaintenancePause) cycle(ctx context.Context, source string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if pause.senderCoord != nil {
		return pause.senderCycle(ctx, source)
	}
	if pause.DecisionAt(source, pause.now()).PauseMeasurements {
		return probeutil.ErrSkipCycle
	}
	return nil
}

func localMaintenanceProbeCounts(cfg Config) (map[string]int, map[string]string) {
	counts := make(map[string]int)
	startupActivity := make(map[string]string)
	for _, p := range cfg.Probes {
		counts[p.Name]++
	}
	for _, p := range cfg.SmokeDNSProbes {
		counts[p.Name]++
	}
	for _, p := range cfg.SmokeSendEmailProbes {
		counts[p.Name]++
	}
	for _, p := range cfg.SmokeQstatProbes {
		counts[p.Name]++
	}
	for _, p := range cfg.SmokeSipSakProbes {
		counts[p.Name]++
	}
	for _, p := range cfg.SmokeIRTTProbes {
		counts[p.Name]++
		startupActivity[p.Name] = "IRTT version subprocess"
	}
	for _, p := range cfg.SmokeNFSProbes {
		counts[p.Name]++
		startupActivity[p.Name] = "NFSping localhost calibration"
	}
	for _, p := range cfg.SmokeAnotherDNSProbes {
		counts[p.Name]++
	}
	for _, p := range cfg.SmokeAnotherSSHProbes {
		counts[p.Name]++
	}
	for _, p := range cfg.SmokeSSHProbes {
		counts[p.Name]++
		if p.InitHost != "" {
			startupActivity[p.Name] = "SSH initialization probe"
		}
	}
	for _, p := range cfg.SmokeEchoPingProbes {
		counts[p.Name]++
	}
	for _, p := range cfg.SmokeCurlProbes {
		counts[p.Name]++
	}
	for _, p := range cfg.SmokeWebProxyFilterProbes {
		counts[p.Name]++
	}
	for _, p := range cfg.SmokeTCPProbes {
		counts[p.Name]++
		startupActivity[p.Name] = "TCPPing localhost calibration"
	}
	for _, p := range cfg.SmokeTraceroutePingProbes {
		counts[p.Name]++
	}
	for _, p := range cfg.MTRProbes {
		counts[p.Name] += 2
	}
	for _, p := range cfg.CommandProbes {
		counts[p.Name] += 2
	}
	for _, p := range cfg.LogProbes {
		counts[p.Name] += 2
	}
	for _, p := range cfg.CustomProbes {
		counts[p.Name] += 2
	}
	return counts, startupActivity
}
