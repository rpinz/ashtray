package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/rpinz/ashtray/internal/smokeping"
)

type receiverMaintenanceCoordination struct {
	config smokeping.ReceiverMaintenanceBarrierConfig
}

func receiverMaintenanceStatePath(cfg Config) string {
	return filepath.Join(cfg.RuntimeDir, "ashtray-receiver-maintenance", "receiver.json")
}

func validateReceiverMaintenanceCheckpoint(cfg Config, selected *receiverMaintenanceCoordination) error {
	if !filepath.IsAbs(cfg.RuntimeDir) {
		if selected != nil {
			return errors.New("coordinated receiver maintenance requires an absolute runtime directory")
		}
		return nil
	}
	dir := filepath.Dir(receiverMaintenanceStatePath(cfg))
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("invalid receiver maintenance checkpoint directory")
	}
	for _, entry := range entries {
		if selected == nil || (entry.Name() != "receiver.json" && entry.Name() != "receiver.json.lock") {
			return errors.New("receiver maintenance checkpoint requires its original schedule; restore it or explicitly archive state")
		}
	}
	return nil
}

func loadCoordinatedReceiverMaintenance(path string, cfg Config) (*MaintenancePause, error) {
	if cfg.SmokeMaster == nil || cfg.SmokeSlave != nil || cfg.SmokeMaster.TLS == nil ||
		len(cfg.SmokeMaster.Senders) != 1 || len(cfg.SmokeTargets) != 1 ||
		len(cfg.SmokeAlerts) != 0 || len(cfg.SmokeRemoteAlerts) != 0 ||
		len(cfg.SmokeRemoteRawLogs) != 0 || len(cfg.SmokeCertificateWatches) != 0 ||
		cfg.SmokeSenderSilenceAlert != nil {
		return nil, errors.New("coordinated receiver maintenance requires TLS and one sender/target without alerts or watchers")
	}
	counts, _ := localMaintenanceProbeCounts(cfg)
	for _, count := range counts {
		if count != 0 {
			return nil, errors.New("coordinated receiver maintenance cannot run local probes")
		}
	}
	file, err := openMaintenanceScheduleFile(path)
	if err != nil {
		return nil, fmt.Errorf("open receiver maintenance schedule: %w", err)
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
		return nil, errors.New("coordinated receiver maintenance requires one enabled window")
	}
	window := doc.Windows[0]
	if window.Action != smokeping.MaintenancePauseMeasurements || len(window.Targets) != 1 ||
		len(window.Senders) != 1 || window.Senders[0] != cfg.SmokeMaster.Senders[0].Name {
		return nil, errors.New("coordinated receiver maintenance requires its explicitly configured sender and target")
	}
	source := smokeSourceID(window.Targets[0])
	target, ok := cfg.SmokeTargets[source]
	if !ok || target.Path != window.Targets[0] || target.Host == "" || target.Pings < 1 || target.Pings > 1000 ||
		(cfg.SmokeHasSlaveAssignments && !smokeping.SenderAssigned(cfg.SmokeTargetSlaves[source], window.Senders[0])) {
		return nil, errors.New("coordinated receiver maintenance target is not assigned to its sender")
	}
	plan, err := smokeping.NewMaintenancePlan(smokeping.MaintenanceConfig{Enabled: true, Windows: doc.Windows})
	if err != nil {
		return nil, err
	}
	coord := &receiverMaintenanceCoordination{config: smokeping.ReceiverMaintenanceBarrierConfig{
		Sender: window.Senders[0], Target: window.Targets[0], Window: window.ID,
		Host: target.Host, Start: window.Start, End: window.End, Generation: 1,
	}}
	if err := validateReceiverMaintenanceCheckpoint(cfg, coord); err != nil {
		return nil, err
	}
	return &MaintenancePause{plan: plan, receiverCoord: coord}, nil
}
