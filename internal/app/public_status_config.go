package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/rpinz/ashtray/internal/publicstatus"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
)

type publicStatusConfig struct {
	Targets []publicStatusTargetConfig `json:"targets"`
}

type publicStatusTargetConfig struct {
	Alias                 string                   `json:"alias"`
	Target                string                   `json:"target"`
	Sender                string                   `json:"sender"`
	Loss                  publicstatus.Thresholds  `json:"loss"`
	Latency               *publicstatus.Thresholds `json:"latency_ms"`
	EntryConfirmations    int                      `json:"entry_confirmations"`
	RecoveryConfirmations int                      `json:"recovery_confirmations"`
}

type publicStatusSelection struct {
	config               publicstatus.Config
	path, source, sender string
	host                 string
	interval             time.Duration
}

// ValidatePublicStatusConfigFromEnvironment performs a read-only check.
func ValidatePublicStatusConfigFromEnvironment(cfg Config) error {
	_, err := loadPublicStatusConfig(cfg)
	return err
}

func loadPublicStatusConfig(cfg Config) ([]publicStatusSelection, error) {
	path, enabled := os.LookupEnv("ASHTRAY_PUBLIC_STATUS_CONFIG")
	if !enabled {
		return nil, nil
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("public status config requires a clean absolute path")
	}
	if cfg.DashboardOutput == "" || cfg.SmokeSlave != nil || len(cfg.SmokeTargets) == 0 {
		return nil, errors.New("public status requires a native dashboard, not sender mode")
	}
	file, err := openMaintenanceScheduleFile(path)
	if err != nil {
		return nil, fmt.Errorf("open public status config: %w", err)
	}
	defer file.Close()
	data, err := readProtectedMaintenanceSchedule(file)
	if err != nil {
		return nil, fmt.Errorf("read public status config: %w", err)
	}
	if err := rejectDuplicateMaintenanceJSONKeys(data); err != nil {
		return nil, fmt.Errorf("invalid public status config: %w", err)
	}
	var raw publicStatusConfig
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&raw); err != nil || len(raw.Targets) == 0 || len(raw.Targets) > 64 {
		return nil, errors.New("public status config requires 1-64 valid targets")
	}
	selections := make([]publicStatusSelection, 0, len(raw.Targets))
	configs := make([]publicstatus.Config, 0, len(raw.Targets))
	for i, entry := range raw.Targets {
		source := smokeSourceID(entry.Target)
		target, ok := cfg.SmokeTargets[source]
		if !ok || target.Path != entry.Target || target.Host == "" {
			return nil, fmt.Errorf("public status target %d is unknown", i+1)
		}
		if _, dynamic := cfg.SmokeDynamicTargets[target.Path]; dynamic {
			return nil, fmt.Errorf("public status target %d is dynamic", i+1)
		}
		identity := "local"
		if entry.Sender == "" {
			if len(cfg.ProbeOutputs[source]) == 0 {
				return nil, fmt.Errorf("public status target %d is not locally monitored", i+1)
			}
		} else {
			allowed := false
			if cfg.SmokeMaster != nil {
				for _, sender := range cfg.SmokeMaster.Senders {
					allowed = allowed || sender.Name == entry.Sender
				}
			} else {
				_, allowed = cfg.SmokeNativeSlaves[entry.Sender]
			}
			if !allowed || (cfg.SmokeHasSlaveAssignments && !smokeping.SenderAssigned(cfg.SmokeTargetSlaves[source], entry.Sender)) {
				return nil, fmt.Errorf("public status target %d is not assigned to a configured sender", i+1)
			}
			identity = "remote:" + entry.Sender
		}
		interval, age, err := publicStatusFreshness(cfg, source, entry.Sender)
		if err != nil {
			return nil, fmt.Errorf("public status target %d: %w", i+1, err)
		}
		binding, err := json.Marshal(struct {
			Target smokeping.SlaveTarget
			Probe  *smokeping.SenderProbeConfig
			RRD    rrd.SmokeConfig
		}{Target: target, Probe: smokeSenderProbeConfig(cfg, source, entry.Sender), RRD: cfg.SmokeRRD["rrd_"+source]})
		if err != nil {
			return nil, fmt.Errorf("public status target %d configuration cannot be bound", i+1)
		}
		digest := sha256.Sum256(binding)
		config := publicstatus.Config{Alias: entry.Alias, Source: source, Target: target.Path, Sender: identity,
			StreamBinding: hex.EncodeToString(digest[:]),
			Loss:          entry.Loss, Latency: entry.Latency, EntryConfirmations: entry.EntryConfirmations,
			RecoveryConfirmations: entry.RecoveryConfirmations, MaxAge: age}
		configs = append(configs, config)
		selections = append(selections, publicStatusSelection{config: config, path: target.Path, source: source, sender: entry.Sender, host: target.Host, interval: interval})
	}
	if err := publicstatus.ValidateConfigs(configs); err != nil {
		return nil, fmt.Errorf("invalid public status configuration: %w", err)
	}
	return selections, nil
}

func publicStatusFreshness(cfg Config, source, sender string) (time.Duration, time.Duration, error) {
	var step time.Duration
	var probe *smokeping.SenderProbeConfig
	if sender != "" {
		probe = smokeSenderProbeConfig(cfg, source, sender)
	}
	if cfg.SmokeSerialSchedule != nil {
		step = cfg.SmokeSerialSchedule.Step
	} else if probe != nil && probe.Step > 0 {
		step = time.Duration(probe.Step) * time.Second
	} else if schedule, ok := cfg.SmokeSchedules[source]; ok {
		step = schedule.Step
	} else if store, ok := cfg.SmokeRRD["rrd_"+source]; ok {
		step = time.Duration(store.Step) * time.Second
	}
	if step <= 0 || step > smokeping.MaxSenderFreshnessThreshold {
		return 0, 0, errors.New("invalid effective measurement interval")
	}
	if sender != "" && cfg.SmokeSenderStaleAfter != 0 {
		if cfg.SmokeSenderStaleAfter < step || cfg.SmokeSenderStaleAfter > smokeping.MaxSenderFreshnessThreshold {
			return 0, 0, errors.New("invalid sender freshness threshold")
		}
		return step, cfg.SmokeSenderStaleAfter, nil
	}
	if step > smokeping.MaxSenderFreshnessThreshold/3 {
		return 0, 0, errors.New("default freshness exceeds the supported limit")
	}
	return step, 3 * step, nil
}
