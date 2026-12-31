package smokeping

import (
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

func parsePresentationColor(value string) (*[3]byte, error) {
	color, err := hex.DecodeString(value)
	if err != nil || len(color) != 3 || value != strings.ToLower(value) {
		return nil, fmt.Errorf("expected six lowercase hexadecimal digits")
	}
	return &[3]byte{color[0], color[1], color[2]}, nil
}

// Chart is one bounded native latest-sample sorter definition.
type Chart struct {
	Name, Menu, Title, Sorter, Format string
	Entries                           int
}

var chartSorter = regexp.MustCompile(`^(StdDev|Max|Loss|Median)\(\s*entries\s*=>\s*([0-9]+)\s*\)$`)
var chartFormat = regexp.MustCompile(`^(?:[^%]|%%)*%[0-9]?(?:\.[0-9])?[eEfFgG](?:[^%]|%%)*$`)

func parseChartSorter(value string) (string, int, error) {
	match := chartSorter.FindStringSubmatch(value)
	if match == nil {
		return "", 0, fmt.Errorf("expected StdDev, Max, Loss or Median(entries=>N)")
	}
	entries, err := strconv.Atoi(match[2])
	if err != nil || entries < 0 || entries > 1000 {
		return "", 0, fmt.Errorf("entries must be between 0 and 1000")
	}
	if entries == 0 {
		entries = 3
	}
	return match[1], entries, nil
}

// TargetReference names an existing local or assigned sender's RRD.
type TargetReference struct {
	Path, Sender string
}

// ComparisonTarget is presentation-only and never creates a probe or RRD.
type ComparisonTarget struct {
	Path, Label, Title, Remark string
	References                 []TargetReference
}

func parseTargetReferences(value string) ([]TargetReference, error) {
	fields := strings.Fields(value)
	if len(fields) == 0 || len(fields) > 32 {
		return nil, fmt.Errorf("require 1 to 32 references")
	}
	seen := make(map[TargetReference]bool)
	var references []TargetReference
	for _, field := range fields {
		path, ok := strings.CutPrefix(field, "/")
		if !ok {
			return nil, fmt.Errorf("references must be absolute target paths")
		}
		path, sender, remote := strings.Cut(path, "~")
		if remote && !safeName.MatchString(sender) {
			return nil, fmt.Errorf("invalid sender reference")
		}
		for _, component := range strings.Split(path, "/") {
			if !safeName.MatchString(component) {
				return nil, fmt.Errorf("invalid target reference path")
			}
		}
		reference := TargetReference{Path: path, Sender: sender}
		if seen[reference] {
			return nil, fmt.Errorf("duplicate target reference")
		}
		seen[reference] = true
		references = append(references, reference)
	}
	return references, nil
}

func validateComparisons(cfg Config) error {
	targets := make(map[string]Target, len(cfg.Targets))
	for _, target := range cfg.Targets {
		targets[target.Path] = target
	}
	for _, comparison := range cfg.Comparisons {
		for _, reference := range comparison.References {
			target, ok := targets[reference.Path]
			if !ok {
				return fmt.Errorf("multihost target %q references unknown measured target %q", comparison.Path, reference.Path)
			}
			if reference.Sender != "" && !SenderAssigned(target.Slaves, reference.Sender) {
				return fmt.Errorf("multihost target %q references unassigned sender %q for %q", comparison.Path, reference.Sender, reference.Path)
			}
		}
	}
	return nil
}
