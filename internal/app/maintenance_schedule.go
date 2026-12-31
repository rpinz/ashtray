package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/rpinz/ashtray/internal/smokeping"
	"golang.org/x/sys/unix"
)

const (
	maxMaintenanceScheduleBytes = 1 << 20
	maxAppMaintenanceWindows    = 256
	maxMaintenanceJSONDepth     = 8
)

type maintenanceScheduleJSON struct {
	Enabled bool
	Windows []smokeping.MaintenanceWindow
}

// LoadMaintenanceSchedule reads and validates a bounded JSON schedule file.
// Target selectors are SmokePing target paths; sender selectors are configured
// SmokePing sender names. An empty sender list is a wildcard covering local
// measurements and all configured remote senders.
func LoadMaintenanceSchedule(path string, cfg Config) (*smokeping.MaintenancePlan, error) {
	file, err := openMaintenanceScheduleFile(path)
	if err != nil {
		return nil, fmt.Errorf("open maintenance schedule: %w", err)
	}
	defer file.Close()
	data, err := readProtectedMaintenanceSchedule(file)
	if err != nil {
		return nil, err
	}
	return DecodeMaintenanceSchedule(bytes.NewReader(data), cfg)
}

func openMaintenanceScheduleFile(path string) (*os.File, error) {
	if path == "" {
		return nil, errors.New("maintenance schedule path is empty")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	absolute = filepath.Clean(absolute)
	components := strings.Split(strings.TrimPrefix(absolute, string(filepath.Separator)), string(filepath.Separator))
	if absolute == string(filepath.Separator) || len(components) == 0 {
		return nil, errors.New("maintenance schedule path must name a file")
	}
	dir, err := unix.Open(string(filepath.Separator), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err := validateMaintenanceDirectory(dir); err != nil {
		_ = unix.Close(dir)
		return nil, fmt.Errorf("unsafe maintenance schedule root: %w", err)
	}
	for _, component := range components[:len(components)-1] {
		next, openErr := unix.Openat(dir, component,
			unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		_ = unix.Close(dir)
		if openErr != nil {
			return nil, fmt.Errorf("open maintenance schedule directory component %q: %w", component, openErr)
		}
		dir = next
		if err := validateMaintenanceDirectory(dir); err != nil {
			_ = unix.Close(dir)
			return nil, fmt.Errorf("unsafe maintenance schedule directory component %q: %w", component, err)
		}
	}
	fd, err := unix.Openat(dir, components[len(components)-1],
		unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	_ = unix.Close(dir)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), absolute), nil
}

func validateMaintenanceDirectory(fd int) error {
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Uid != 0 && stat.Uid != uint32(os.Geteuid()) {
		return errors.New("directory must be owned by root or the current user")
	}
	if stat.Mode&0022 != 0 && stat.Mode&unix.S_ISVTX == 0 {
		return errors.New("writable directory must have the sticky bit set")
	}
	return nil
}

func readProtectedMaintenanceSchedule(file *os.File) ([]byte, error) {
	var stat unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &stat); err != nil {
		return nil, fmt.Errorf("stat maintenance schedule: %w", err)
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0077 != 0 ||
		stat.Uid != uint32(os.Geteuid()) {
		return nil, errors.New("maintenance schedule must be an owner-private regular file")
	}
	if stat.Size < 0 || stat.Size > maxMaintenanceScheduleBytes {
		return nil, fmt.Errorf("maintenance schedule exceeds %d bytes", maxMaintenanceScheduleBytes)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxMaintenanceScheduleBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read maintenance schedule: %w", err)
	}
	if len(data) > maxMaintenanceScheduleBytes {
		return nil, fmt.Errorf("maintenance schedule exceeds %d bytes", maxMaintenanceScheduleBytes)
	}
	return data, nil
}

// DecodeMaintenanceSchedule strictly decodes and validates a bounded JSON
// schedule against the app's configured SmokePing targets and sender topology.
// Its output is a static plan; reload the same schedule with the same Config
// after restart. Callers are responsible for detector-state persistence.
func DecodeMaintenanceSchedule(reader io.Reader, cfg Config) (*smokeping.MaintenancePlan, error) {
	if reader == nil {
		return nil, errors.New("maintenance schedule reader is nil")
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxMaintenanceScheduleBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read maintenance schedule: %w", err)
	}
	if len(data) > maxMaintenanceScheduleBytes {
		return nil, fmt.Errorf("maintenance schedule exceeds %d bytes", maxMaintenanceScheduleBytes)
	}
	if err := rejectDuplicateMaintenanceJSONKeys(data); err != nil {
		return nil, fmt.Errorf("parse maintenance schedule: %w", err)
	}
	config, err := parseMaintenanceScheduleJSON(data)
	if err != nil {
		return nil, err
	}
	if len(config.Windows) > maxAppMaintenanceWindows {
		return nil, fmt.Errorf("maintenance schedule exceeds %d windows", maxAppMaintenanceWindows)
	}
	if len(config.Windows) == 0 && !config.Enabled {
		return smokeping.NewMaintenancePlan(smokeping.MaintenanceConfig{})
	}

	// Validate the full schedule even when disabled so malformed or stale
	// references cannot become active later merely by toggling Enabled.
	plan, err := smokeping.NewMaintenancePlan(smokeping.MaintenanceConfig{
		Enabled: true, Windows: config.Windows,
	})
	if err != nil {
		return nil, fmt.Errorf("validate maintenance schedule: %w", err)
	}
	if err := validateMaintenanceReferences(cfg, config.Windows); err != nil {
		return nil, err
	}
	if !config.Enabled {
		return smokeping.NewMaintenancePlan(smokeping.MaintenanceConfig{})
	}
	return plan, nil
}

func parseMaintenanceScheduleJSON(data []byte) (maintenanceScheduleJSON, error) {
	var config maintenanceScheduleJSON
	object, err := maintenanceJSONObject(data, "schedule")
	if err != nil {
		return config, err
	}
	for key := range object {
		if key != "enabled" && key != "windows" {
			return config, fmt.Errorf("maintenance schedule has unknown field %q", key)
		}
	}
	if raw, exists := object["enabled"]; exists {
		if isJSONNull(raw) {
			return config, errors.New("maintenance schedule enabled must be a boolean")
		}
		if err := json.Unmarshal(raw, &config.Enabled); err != nil {
			return config, fmt.Errorf("maintenance schedule enabled must be a boolean: %w", err)
		}
	}
	rawWindows, exists := object["windows"]
	if !exists {
		if config.Enabled {
			return config, errors.New("enabled maintenance schedule requires windows")
		}
		return config, nil
	}
	if isJSONNull(rawWindows) {
		return config, errors.New("maintenance schedule windows must be an array")
	}
	var windows []json.RawMessage
	if err := json.Unmarshal(rawWindows, &windows); err != nil {
		return config, fmt.Errorf("maintenance schedule windows must be an array: %w", err)
	}
	if len(windows) > maxAppMaintenanceWindows {
		return config, fmt.Errorf("maintenance schedule exceeds %d windows", maxAppMaintenanceWindows)
	}
	config.Windows = make([]smokeping.MaintenanceWindow, 0, len(windows))
	for i, rawWindow := range windows {
		window, err := parseMaintenanceWindowJSON(rawWindow)
		if err != nil {
			return config, fmt.Errorf("maintenance window %d: %w", i, err)
		}
		config.Windows = append(config.Windows, window)
	}
	return config, nil
}

func parseMaintenanceWindowJSON(data []byte) (smokeping.MaintenanceWindow, error) {
	var window smokeping.MaintenanceWindow
	object, err := maintenanceJSONObject(data, "window")
	if err != nil {
		return window, err
	}
	for key := range object {
		switch key {
		case "id", "start", "end", "targets", "senders", "action":
		default:
			return window, fmt.Errorf("unknown field %q", key)
		}
	}
	if window.ID, err = maintenanceJSONString(object, "id"); err != nil {
		return window, err
	}
	startText, err := maintenanceJSONString(object, "start")
	if err != nil {
		return window, err
	}
	window.Start, err = smokeping.ParseMaintenanceTime(startText)
	if err != nil {
		return window, fmt.Errorf("invalid start: %w", err)
	}
	endText, err := maintenanceJSONString(object, "end")
	if err != nil {
		return window, err
	}
	window.End, err = smokeping.ParseMaintenanceTime(endText)
	if err != nil {
		return window, fmt.Errorf("invalid end: %w", err)
	}
	action, err := maintenanceJSONString(object, "action")
	if err != nil {
		return window, err
	}
	window.Action = smokeping.MaintenanceAction(action)
	window.Targets, err = maintenanceStringArray(object, "targets")
	if err != nil {
		return window, err
	}
	window.Senders, err = maintenanceStringArray(object, "senders")
	if err != nil {
		return window, err
	}
	return window, nil
}

func maintenanceJSONObject(data []byte, label string) (map[string]json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, fmt.Errorf("%s must be a JSON object: %w", label, err)
	}
	if object == nil {
		return nil, fmt.Errorf("%s must be a JSON object", label)
	}
	return object, nil
}

func maintenanceJSONString(object map[string]json.RawMessage, key string) (string, error) {
	raw, exists := object[key]
	if !exists || isJSONNull(raw) {
		return "", fmt.Errorf("%s must be a string", key)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("%s must be a string: %w", key, err)
	}
	return value, nil
}

func maintenanceStringArray(object map[string]json.RawMessage, key string) ([]string, error) {
	raw, exists := object[key]
	if !exists {
		return nil, nil
	}
	if isJSONNull(raw) {
		return nil, fmt.Errorf("%s must be an array of strings", key)
	}
	var values []json.RawMessage
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, fmt.Errorf("%s must be an array of strings: %w", key, err)
	}
	result := make([]string, len(values))
	for i, rawValue := range values {
		if isJSONNull(rawValue) || json.Unmarshal(rawValue, &result[i]) != nil {
			return nil, fmt.Errorf("%s[%d] must be a string", key, i)
		}
	}
	return result, nil
}

func isJSONNull(data []byte) bool {
	return bytes.Equal(bytes.TrimSpace(data), []byte("null"))
}

func rejectDuplicateMaintenanceJSONKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := scanMaintenanceJSONValue(decoder, 0); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return err
	}
	return nil
}

func scanMaintenanceJSONValue(decoder *json.Decoder, depth int) error {
	if depth > maxMaintenanceJSONDepth {
		return errors.New("JSON nesting exceeds the limit")
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for decoder.More() {
			token, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := token.(string)
			if !ok {
				return errors.New("object key is not a string")
			}
			if _, duplicate := seen[key]; duplicate {
				return fmt.Errorf("duplicate JSON field %q", key)
			}
			seen[key] = struct{}{}
			if err := scanMaintenanceJSONValue(decoder, depth+1); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim('}') {
			return errors.New("invalid JSON object")
		}
	case '[':
		for decoder.More() {
			if err := scanMaintenanceJSONValue(decoder, depth+1); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil || closing != json.Delim(']') {
			return errors.New("invalid JSON array")
		}
	default:
		return errors.New("unexpected JSON delimiter")
	}
	return nil
}

func validateMaintenanceReferences(cfg Config, windows []smokeping.MaintenanceWindow) error {
	targetSources := make(map[string]string, len(cfg.SmokeTargets))
	for source, target := range cfg.SmokeTargets {
		if target.Path == "" {
			continue
		}
		if previous, exists := targetSources[target.Path]; exists && previous != source {
			return fmt.Errorf("ambiguous configured SmokePing target path %q", target.Path)
		}
		targetSources[target.Path] = source
	}

	configuredSenders := make(map[string]bool)
	if cfg.SmokeMaster != nil {
		for _, sender := range cfg.SmokeMaster.Senders {
			if sender.Name != "" {
				configuredSenders[sender.Name] = true
			}
		}
	}
	if cfg.SmokeSlave != nil && cfg.SmokeSlave.SlaveName != "" {
		configuredSenders[cfg.SmokeSlave.SlaveName] = true
	}

	for _, window := range windows {
		sources := make([]string, 0, len(window.Targets))
		for _, path := range window.Targets {
			source, exists := targetSources[path]
			if !exists {
				return fmt.Errorf("maintenance window %q references unknown SmokePing target %q", window.ID, path)
			}
			sources = append(sources, source)
		}
		for _, sender := range window.Senders {
			if !configuredSenders[sender] {
				return fmt.Errorf("maintenance window %q references unknown SmokePing sender %q", window.ID, sender)
			}
			if !cfg.SmokeHasSlaveAssignments {
				continue
			}
			assigned := false
			for path, source := range targetSources {
				if len(sources) != 0 && !containsMaintenanceSource(sources, source) {
					continue
				}
				if smokeping.SenderAssigned(cfg.SmokeTargetSlaves[source], sender) {
					assigned = true
					continue
				}
				if len(sources) != 0 {
					return fmt.Errorf("maintenance window %q sender %q is not assigned to target %q", window.ID, sender, path)
				}
			}
			if !assigned {
				return fmt.Errorf("maintenance window %q sender %q has no configured target assignment", window.ID, sender)
			}
		}
	}
	return nil
}

func containsMaintenanceSource(sources []string, source string) bool {
	for _, candidate := range sources {
		if candidate == source {
			return true
		}
	}
	return false
}
