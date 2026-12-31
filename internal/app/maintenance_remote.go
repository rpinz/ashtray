package app

import (
	"errors"
	"fmt"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

type maintenanceRemoteKey struct{ sender, target string }

// loadRemoteMaintenanceSuppression supports bounded alert recipients and one
// numeric loss or RTT edge detector per explicit remote sender/target.
func loadRemoteMaintenanceSuppression(path string, cfg Config) (*MaintenancePause, error) {
	if cfg.SmokeMaster == nil || cfg.SmokeSlave != nil {
		return nil, errors.New("notification suppression requires a receiver")
	}
	if cfg.SmokeSenderSilenceAlert != nil || len(cfg.SmokeCertificateWatches) != 0 {
		return nil, errors.New("notification suppression cannot coexist with sender-silence alerts or certificate watches")
	}
	file, err := openMaintenanceScheduleFile(path)
	if err != nil {
		return nil, fmt.Errorf("open maintenance schedule: %w", err)
	}
	defer file.Close()
	data, err := readProtectedMaintenanceSchedule(file)
	if err != nil {
		return nil, err
	}
	if err := rejectDuplicateMaintenanceJSONKeys(data); err != nil {
		return nil, err
	}
	config, err := parseMaintenanceScheduleJSON(data)
	if err != nil {
		return nil, err
	}
	if !config.Enabled {
		return nil, errors.New("receiver maintenance schedule must be enabled")
	}
	plan, err := smokeping.NewMaintenancePlan(smokeping.MaintenanceConfig{Enabled: true, Windows: config.Windows})
	if err != nil {
		return nil, err
	}
	if err := validateMaintenanceReferences(cfg, config.Windows); err != nil {
		return nil, err
	}
	targets := make(map[string]string, len(cfg.SmokeTargets))
	for source, target := range cfg.SmokeTargets {
		targets[target.Path] = source
	}
	selected := make(map[maintenanceRemoteKey]bool)
	for _, window := range config.Windows {
		if window.Action != smokeping.MaintenanceSuppressNotifications || len(window.Targets) != 1 || len(window.Senders) == 0 {
			return nil, errors.New("receiver maintenance requires suppress-notifications, exactly one target and explicit senders per window")
		}
		path := window.Targets[0]
		source, ok := targets[path]
		if !ok {
			return nil, fmt.Errorf("unknown maintenance target %q", path)
		}
		alert, ok := cfg.SmokeRemoteAlerts[source]
		if !ok {
			return nil, fmt.Errorf("maintenance target %q has no remote alert", path)
		}
		if alert.Target.Path != path || alert.Target.Host != cfg.SmokeTargets[source].Host {
			return nil, fmt.Errorf("maintenance target %q has inconsistent alert identity", path)
		}
		for _, local := range cfg.SmokeAlerts {
			if local.Target.Path == path {
				return nil, fmt.Errorf("maintenance target %q also has independent local alerts", path)
			}
		}
		if err := smokeping.ValidateMaintenanceAlertConfig(alert); err != nil {
			return nil, fmt.Errorf("maintenance target %q: %w", path, err)
		}
		for _, sender := range window.Senders {
			if cfg.SmokeHasSlaveAssignments && !smokeping.SenderAssigned(cfg.SmokeTargetSlaves[source], sender) {
				return nil, fmt.Errorf("maintenance sender %q is not assigned to target %q", sender, path)
			}
			freshness, err := senderFreshness(cfg, source, sender, time.Now())
			if err != nil {
				return nil, fmt.Errorf("maintenance sender freshness: %w", err)
			}
			plan, err = plan.WithReceiverAlertFreshness(sender, path, freshness)
			if err != nil {
				return nil, err
			}
			selected[maintenanceRemoteKey{sender: sender, target: path}] = true
		}
	}
	return &MaintenancePause{plan: plan, remote: selected, now: time.Now}, nil
}

func (pause *MaintenancePause) remoteAlertPlan(sender, target string) *smokeping.MaintenancePlan {
	if pause != nil && pause.remote[maintenanceRemoteKey{sender: sender, target: target}] {
		return pause.plan
	}
	return nil
}
