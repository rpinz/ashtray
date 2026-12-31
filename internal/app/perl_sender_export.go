package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/rpinz/ashtray/internal/smokeping"
)

type perlSenderExportFile struct {
	Senders []perlSenderExportEntry `json:"senders"`
}

type perlSenderExportEntry struct {
	Name       string `json:"name"`
	Generation int64  `json:"generation"`
	DataDir    string `json:"datadir"`
	Binary     string `json:"binary"`
}

func loadPerlSenderExports(cfg Config) (map[string]*smokeping.PerlExportConfig, error) {
	path, enabled := os.LookupEnv("ASHTRAY_PERL_SENDER_EXPORT_CONFIG")
	if !enabled {
		return nil, nil
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("Perl sender export config requires a clean absolute path")
	}
	if cfg.SmokeMaster == nil || cfg.SmokeMaster.TLS == nil || !cfg.SmokeHasSlaveAssignments {
		return nil, errors.New("Perl sender export requires a TLS receiver and explicit native sender assignments")
	}
	file, err := openMaintenanceScheduleFile(path)
	if err != nil {
		return nil, fmt.Errorf("open Perl sender export config: %w", err)
	}
	defer file.Close()
	data, err := readProtectedMaintenanceSchedule(file)
	if err != nil {
		return nil, fmt.Errorf("read Perl sender export config: %w", err)
	}
	check := json.NewDecoder(bytes.NewReader(data))
	if err := checkDualStackJSON(check, 0); err != nil {
		return nil, fmt.Errorf("parse Perl sender export config: %w", err)
	}
	if _, err := check.Token(); err != io.EOF {
		return nil, errors.New("Perl sender export config requires a single JSON object")
	}
	var input perlSenderExportFile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return nil, fmt.Errorf("decode Perl sender export config: %w", err)
	}
	if len(input.Senders) == 0 || len(input.Senders) > 64 {
		return nil, errors.New("Perl sender export config requires 1-64 senders")
	}
	known := make(map[string]bool, len(cfg.SmokeMaster.Senders))
	for _, sender := range cfg.SmokeMaster.Senders {
		known[sender.Name] = true
	}
	exports := make(map[string]*smokeping.PerlExportConfig, len(input.Senders))
	for _, entry := range input.Senders {
		if !known[entry.Name] || exports[entry.Name] != nil {
			return nil, fmt.Errorf("unknown or duplicate Perl export sender %q", entry.Name)
		}
		if entry.Generation <= 0 || !filepath.IsAbs(entry.DataDir) || filepath.Clean(entry.DataDir) != entry.DataDir ||
			!filepath.IsAbs(entry.Binary) || filepath.Clean(entry.Binary) != entry.Binary {
			return nil, fmt.Errorf("Perl export sender %q requires a positive generation and clean absolute sender paths", entry.Name)
		}
		exports[entry.Name] = &smokeping.PerlExportConfig{
			Generation: entry.Generation, DataDir: entry.DataDir, Binary: entry.Binary,
		}
	}
	return exports, nil
}
