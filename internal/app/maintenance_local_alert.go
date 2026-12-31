package app

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func loadStandaloneMaintenance(path string, cfg Config) (*MaintenancePause, error) {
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
	suppress, pause := false, false
	for _, window := range config.Windows {
		suppress = suppress || window.Action == smokeping.MaintenanceSuppressNotifications
		pause = pause || window.Action == smokeping.MaintenancePauseMeasurements
	}
	if suppress && pause {
		return nil, errors.New("local measurement pause and notification suppression cannot be mixed")
	}
	if !suppress {
		return DecodeLocalMaintenancePause(bytes.NewReader(data), cfg, "")
	}
	if !config.Enabled {
		return nil, errors.New("local notification suppression schedule must be enabled")
	}
	if !filepath.IsAbs(cfg.RuntimeDir) {
		return nil, errors.New("local notification suppression requires an absolute runtime directory")
	}
	if cfg.SmokeSenderSilenceAlert != nil || len(cfg.SmokeCertificateWatches) != 0 {
		return nil, errors.New("local notification suppression cannot coexist with sender-silence alerts or certificate watches")
	}
	plan, err := smokeping.NewMaintenancePlan(smokeping.MaintenanceConfig{Enabled: true, Windows: config.Windows})
	if err != nil {
		return nil, err
	}
	if err := validateMaintenanceReferences(cfg, config.Windows); err != nil {
		return nil, err
	}
	probes, _ := localMaintenanceProbeCounts(cfg)
	paths := make(map[string]string, len(cfg.SmokeTargets))
	for source, target := range cfg.SmokeTargets {
		if target.Path != "" {
			paths[target.Path] = source
		}
	}
	selected := make(map[string]string)
	for _, window := range config.Windows {
		if window.Action != smokeping.MaintenanceSuppressNotifications || len(window.Targets) != 1 || len(window.Senders) != 0 {
			return nil, fmt.Errorf("local maintenance window %q requires one target and no sender selector", window.ID)
		}
		path := window.Targets[0]
		source, ok := paths[path]
		if !ok || source != smokeSourceID(path) || probes[source] != 1 {
			return nil, fmt.Errorf("local maintenance target %q requires exactly one native local probe", path)
		}
		var alertName string
		for name, alert := range cfg.SmokeAlerts {
			if alert.Target.Path != path {
				continue
			}
			if alertName != "" || alert.Target.Host != cfg.SmokeTargets[source].Host {
				return nil, fmt.Errorf("local maintenance target %q has ambiguous alert identity", path)
			}
			if alert.Sender != "" || alert.StateFile != "" || alert.LocalMaintenance || alert.Maintenance != nil ||
				alert.Target.CertificateWatch != nil {
				return nil, fmt.Errorf("local maintenance target %q has an incompatible alert identity or watcher", path)
			}
			if err := smokeping.ValidateMaintenanceAlertConfig(alert); err != nil {
				return nil, fmt.Errorf("local maintenance target %q: %w", path, err)
			}
			alertName = name
		}
		if alertName == "" {
			return nil, fmt.Errorf("local maintenance target %q has no local alert", path)
		}
		alertRoutes := 0
		for _, output := range cfg.ProbeOutputs[source] {
			if localOutputKinds(cfg, output) != 1 {
				return nil, fmt.Errorf("local maintenance target %q has missing or ambiguous output %q", path, output)
			}
			switch {
			case output == alertName:
				alertRoutes++
			case output == cfg.DashboardOutput && cfg.DashboardOutput != "":
			case cfg.SmokeRRD[output].Filename != "":
			case cfg.SmokeRawLogs[output].Base != "":
			default:
				return nil, fmt.Errorf("local maintenance target %q has unsupported output %q", path, output)
			}
		}
		if alertRoutes != 1 {
			return nil, fmt.Errorf("local maintenance target %q must route to exactly one alert output", path)
		}
		for other, outputs := range cfg.ProbeOutputs {
			if other == source {
				continue
			}
			for _, output := range outputs {
				if output == alertName {
					return nil, fmt.Errorf("local maintenance alert %q is shared by multiple probes", alertName)
				}
			}
		}
		selected[alertName] = path
	}
	return &MaintenancePause{plan: plan, localAlerts: selected, now: time.Now}, nil
}

func localOutputKinds(cfg Config, name string) int {
	count := 0
	if name == cfg.DashboardOutput && name != "" {
		count++
	}
	if _, ok := cfg.SmokeAlerts[name]; ok {
		count++
	}
	if _, ok := cfg.CustomOutputs[name]; ok {
		count++
	}
	if _, ok := cfg.Whisper[name]; ok {
		count++
	}
	if _, ok := cfg.RRD[name]; ok {
		count++
	}
	if _, ok := cfg.SmokeRRD[name]; ok {
		count++
	}
	if _, ok := cfg.SmokeRawLogs[name]; ok {
		count++
	}
	if _, ok := cfg.Graphite[name]; ok {
		count++
	}
	if _, ok := cfg.ZeroMQ[name]; ok {
		count++
	}
	if _, ok := cfg.Prometheus[name]; ok {
		count++
	}
	return count
}

func validateLocalMaintenanceCheckpoints(cfg Config, maintenance *MaintenancePause) error {
	if maintenance != nil && maintenance.plan != nil {
		for _, target := range maintenance.localAlerts {
			path := smokeping.LocalMaintenanceAlertStateFile(cfg.RuntimeDir, target)
			if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
				if os.Getenv("ASHTRAY_LOCAL_MAINTENANCE_BASELINE") != "cleared" {
					return errors.New("initial local suppression requires ASHTRAY_LOCAL_MAINTENANCE_BASELINE=cleared after settling existing incidents")
				}
			} else if err != nil {
				return fmt.Errorf("local maintenance checkpoint: %w", err)
			}
		}
	}
	dir := filepath.Dir(smokeping.LocalMaintenanceAlertStateFile(cfg.RuntimeDir, ""))
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("local maintenance checkpoint directory: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("invalid local maintenance checkpoint directory")
	}
	expected := make(map[string]bool)
	if maintenance != nil && maintenance.plan != nil {
		for _, target := range maintenance.localAlerts {
			name := filepath.Base(smokeping.LocalMaintenanceAlertStateFile(cfg.RuntimeDir, target))
			expected[name], expected[name+".lock"] = true, true
		}
	}
	for _, entry := range entries {
		if !expected[entry.Name()] {
			return fmt.Errorf("local maintenance checkpoint %q requires its original schedule; restore it or explicitly archive state", entry.Name())
		}
	}
	return nil
}
