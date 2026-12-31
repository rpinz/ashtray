package app

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	probeutil "github.com/rpinz/ashtray/internal/probe"
	"github.com/rpinz/ashtray/internal/smokeping"
)

type senderMaintenanceCoordination struct {
	config       smokeping.ReceiverMaintenanceBarrierConfig
	state        *smokeping.ReceiverMaintenanceBarrier
	slave        *smokeping.SlaveOutput
	rootsBinding string
}

func senderMaintenanceStatePath(cfg Config) string {
	return filepath.Join(cfg.RuntimeDir, "ashtray-sender-maintenance", "sender.json")
}

func validateSenderMaintenanceCheckpoint(cfg Config, selected *senderMaintenanceCoordination) error {
	if !filepath.IsAbs(cfg.RuntimeDir) {
		if selected != nil {
			return errors.New("coordinated sender maintenance requires an absolute runtime directory")
		}
		return nil
	}
	dir := filepath.Dir(senderMaintenanceStatePath(cfg))
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("invalid sender maintenance checkpoint directory")
	}
	for _, entry := range entries {
		if selected == nil || (entry.Name() != "sender.json" && entry.Name() != "sender.json.lock") {
			return errors.New("sender maintenance checkpoint requires its original schedule; restore it or explicitly archive state")
		}
	}
	return nil
}

func loadCoordinatedSenderMaintenance(path string, cfg Config) (*MaintenancePause, error) {
	if os.Getenv("ASHTRAY_COORDINATED_SENDER_MAINTENANCE") != "1" {
		return nil, errors.New("distributed maintenance is unsupported without explicit coordinated sender opt-in")
	}
	if cfg.SmokeSlave == nil || cfg.SmokeMaster != nil || cfg.SmokeSenderSilenceAlert != nil ||
		len(cfg.SmokeCertificateWatches) != 0 || len(cfg.SmokeAlerts) != 0 || len(cfg.SmokeRemoteAlerts) != 0 ||
		len(cfg.SmokeSlave.Targets) != 1 {
		return nil, errors.New("coordinated sender maintenance requires one sender target without alerts or watchers")
	}
	u, err := url.Parse(cfg.SmokeSlave.MasterURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "/smokeping" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("coordinated sender maintenance requires an HTTPS Go receiver endpoint")
	}
	file, err := openMaintenanceScheduleFile(path)
	if err != nil {
		return nil, fmt.Errorf("open sender maintenance schedule: %w", err)
	}
	defer file.Close()
	data, err := readProtectedMaintenanceSchedule(file)
	if err != nil {
		return nil, err
	}
	if err := rejectDuplicateMaintenanceJSONKeys(data); err != nil {
		return nil, err
	}
	doc, err := parseMaintenanceScheduleJSON(data)
	if err != nil {
		return nil, err
	}
	if !doc.Enabled || len(doc.Windows) != 1 {
		return nil, errors.New("coordinated sender maintenance requires exactly one enabled window")
	}
	window := doc.Windows[0]
	if window.Action != smokeping.MaintenancePauseMeasurements || len(window.Targets) != 1 ||
		len(window.Senders) != 1 || window.Senders[0] != cfg.SmokeSlave.SlaveName {
		return nil, errors.New("coordinated sender maintenance requires one explicit local sender and target")
	}
	plan, err := smokeping.NewMaintenancePlan(smokeping.MaintenanceConfig{Enabled: true, Windows: doc.Windows})
	if err != nil {
		return nil, err
	}
	source := smokeSourceID(window.Targets[0])
	target, ok := cfg.SmokeSlave.Targets[source]
	configured, configuredOK := cfg.SmokeTargets[source]
	counts, startup := localMaintenanceProbeCounts(cfg)
	if !ok || !configuredOK || target.Path != window.Targets[0] || target.Host == "" || configured.Path != target.Path ||
		configured.Host != target.Host || target.Pings <= 0 || target.Pings != configured.Pings ||
		counts[source] != 1 || startup[source] != "" {
		return nil, errors.New("coordinated sender maintenance requires one matching local probe without startup activity")
	}
	if outputs := cfg.ProbeOutputs[source]; len(outputs) != 1 || outputs[0] != "smoke_slave" {
		return nil, errors.New("coordinated sender maintenance requires exclusive sender output")
	}
	for other, outputs := range cfg.ProbeOutputs {
		if other != source {
			for _, output := range outputs {
				if output == "smoke_slave" {
					return nil, errors.New("coordinated sender maintenance cannot share sender output")
				}
			}
		}
	}
	coord := &senderMaintenanceCoordination{config: smokeping.ReceiverMaintenanceBarrierConfig{
		Sender: window.Senders[0], Target: window.Targets[0], Window: window.ID,
		Host: target.Host, Start: window.Start, End: window.End, Generation: 1,
	}}
	var roots *x509.CertPool
	if caPath, set := os.LookupEnv("ASHTRAY_COORDINATED_SENDER_CA_FILE"); set {
		if !filepath.IsAbs(caPath) {
			return nil, errors.New("coordinated sender CA path must be absolute")
		}
		caFile, err := openMaintenanceScheduleFile(caPath)
		if err != nil {
			return nil, fmt.Errorf("open coordinated sender CA: %w", err)
		}
		data, err := readProtectedMaintenanceSchedule(caFile)
		_ = caFile.Close()
		if err != nil {
			return nil, err
		}
		roots = x509.NewCertPool()
		if !roots.AppendCertsFromPEM(data) {
			return nil, errors.New("coordinated sender CA file has no valid certificates")
		}
		digest := sha256.Sum256(data)
		coord.rootsBinding = hex.EncodeToString(digest[:])
	}
	if err := validateSenderMaintenanceCheckpoint(cfg, coord); err != nil {
		return nil, err
	}
	return &MaintenancePause{plan: plan, sender: window.Senders[0], targets: map[string]string{source: window.Targets[0]},
		senderCoord: coord, senderRoots: roots, now: time.Now}, nil
}

func (pause *MaintenancePause) bindSenderMaintenance(cfg Config, slave *smokeping.SlaveOutput) error {
	if pause == nil || pause.senderCoord == nil {
		return nil
	}
	binding, err := slave.MaintenanceStateBinding()
	if err != nil {
		return err
	}
	if err := slave.SetMaintenanceRoots(pause.senderRoots); err != nil {
		return err
	}
	if pause.senderCoord.rootsBinding != "" {
		digest := sha256.Sum256([]byte(binding + "\x00" + pause.senderCoord.rootsBinding))
		binding = hex.EncodeToString(digest[:])
	}
	path := senderMaintenanceStatePath(cfg)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	stateConfig := pause.senderCoord.config
	stateConfig.Binding = binding
	state, err := smokeping.OpenReceiverMaintenanceBarrier(path, stateConfig)
	if err != nil {
		return err
	}
	pause.senderCoord.state, pause.senderCoord.slave = state, slave
	return nil
}

func (pause *MaintenancePause) closeSenderMaintenance() error {
	if pause != nil && pause.senderCoord != nil && pause.senderCoord.state != nil {
		return pause.senderCoord.state.Close()
	}
	return nil
}

func (pause *MaintenancePause) senderCycle(ctx context.Context, source string) error {
	coord := pause.senderCoord
	if _, ok := pause.targets[source]; !ok {
		return nil
	}
	if coord.state == nil || coord.slave == nil {
		return errors.New("coordinated sender maintenance is not initialized")
	}
	now := pause.now()
	if now.Before(coord.config.Start) {
		return coord.state.ApplySample(now, 0, func() error { return nil })
	}
	if !now.Before(coord.config.End) {
		if now.Unix() <= coord.config.End.Unix() {
			return probeutil.ErrSkipCycle
		}
		if err := coord.slave.SendMaintenanceControl(ctx, pause.senderRoots, coord.config, "ready"); err != nil {
			return fmt.Errorf("receiver maintenance readiness: %w", err)
		}
		if err := coord.state.Resume(pause.now(), func(smokeping.ReceiverMaintenanceBarrierConfig) error { return nil }); err != nil {
			return err
		}
		return coord.state.ApplySample(pause.now(), coord.config.Generation, func() error {
			return coord.slave.EnableMaintenanceGeneration(coord.config.Generation)
		})
	}
	if err := coord.slave.PrepareMaintenanceControl(ctx); err != nil {
		return err
	}
	if err := coord.state.Begin(now, func(smokeping.ReceiverMaintenanceBarrierConfig) error { return nil }); err != nil {
		return err
	}
	if err := coord.slave.SendMaintenanceControl(ctx, pause.senderRoots, coord.config, "begin"); err != nil {
		return fmt.Errorf("receiver maintenance barrier: %w", err)
	}
	if err := coord.slave.SendMaintenanceControl(ctx, pause.senderRoots, coord.config, "ack"); err != nil {
		return fmt.Errorf("receiver maintenance acknowledgement: %w", err)
	}
	if err := coord.state.Acknowledge(pause.now(), coord.config.Generation); err != nil {
		return err
	}
	return probeutil.ErrSkipCycle
}
