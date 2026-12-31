package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/rpinz/ashtray/internal/web"
)

// Timing diagnostics are enabled solely by a private, local operator file.
func timingDiagnosticsFromEnvironment(cfg Config, auth *web.DashboardAuth) (*web.TimingDiagnostics, error) {
	path, enabled := os.LookupEnv("ASHTRAY_TIMING_DIAGNOSTICS_CONFIG")
	if !enabled {
		return nil, nil
	}
	if auth == nil || cfg.DashboardOutput == "" {
		return nil, errors.New("timing diagnostics require an authenticated dashboard")
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("timing diagnostics config path must be absolute")
	}
	file, err := openIncidentTraceConfig(path)
	if err != nil {
		return nil, fmt.Errorf("open timing diagnostics config: %w", err)
	}
	defer file.Close()
	if err := validateIncidentTraceConfigFile(file); err != nil {
		return nil, errors.New("timing diagnostics config must be a regular owner-private file owned by this user")
	}
	data, err := io.ReadAll(io.LimitReader(file, 64<<10+1))
	if err != nil || len(data) > 64<<10 {
		return nil, errors.New("timing diagnostics config cannot be read or exceeds 64 KiB")
	}
	return parseTimingDiagnostics(data)
}

func parseTimingDiagnostics(data []byte) (*web.TimingDiagnostics, error) {
	check := json.NewDecoder(bytes.NewReader(data))
	if err := uniqueTimingJSON(check, 0); err != nil {
		return nil, errors.New("timing diagnostics config has invalid or duplicate fields")
	}
	if _, err := check.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("timing diagnostics config has trailing data")
	}
	var cfg struct {
		Targets []web.TimingTarget `json:"targets"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, errors.New("invalid timing diagnostics config")
	}
	return web.NewTimingDiagnostics(cfg.Targets)
}

func uniqueTimingJSON(dec *json.Decoder, depth int) error {
	if depth > 16 {
		return errors.New("configuration nesting too deep")
	}
	token, err := dec.Token()
	if err != nil {
		return err
	}
	delim, composite := token.(json.Delim)
	if !composite {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			key, err := dec.Token()
			name, ok := key.(string)
			if err != nil || !ok || seen[name] {
				return errors.New("invalid or duplicate key")
			}
			seen[name] = true
			if err := uniqueTimingJSON(dec, depth+1); err != nil {
				return err
			}
		}
	case '[':
		for dec.More() {
			if err := uniqueTimingJSON(dec, depth+1); err != nil {
				return err
			}
		}
	default:
		return errors.New("unexpected delimiter")
	}
	_, err = dec.Token()
	return err
}
