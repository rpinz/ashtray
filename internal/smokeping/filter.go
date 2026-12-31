package smokeping

import (
	"fmt"
	"regexp"
	"strings"
)

// FilterTargets applies SmokePing's OR-combined, path-prefix regular expressions.
func FilterTargets(cfg Config, expressions []string) (Config, error) {
	if len(expressions) == 0 {
		return cfg, nil
	}
	type filter struct {
		negative bool
		regex    *regexp.Regexp
	}
	filters := make([]filter, 0, len(expressions))
	for _, expression := range expressions {
		if expression == "" {
			return Config{}, fmt.Errorf("empty SmokePing filter")
		}
		negative := strings.HasPrefix(expression, "!") && len(expression) > 1
		if negative {
			expression = expression[1:]
		}
		regex, err := regexp.Compile("^" + expression)
		if err != nil {
			return Config{}, fmt.Errorf("invalid SmokePing filter %q: %w", expression, err)
		}
		filters = append(filters, filter{negative: negative, regex: regex})
	}
	return selectTargets(cfg, func(target Target) bool {
		for _, filter := range filters {
			if filter.regex.MatchString("/"+target.Path) != filter.negative {
				return true
			}
		}
		return false
	}, "SmokePing filters matched no targets")
}

// SenderAssigned reports whether a sender appears in an inherited slave list.
func SenderAssigned(slaves []string, sender string) bool {
	for _, name := range slaves {
		if name == sender {
			return true
		}
	}
	return false
}

// FilterTargetsForSender selects only targets assigned to the named sender.
func FilterTargetsForSender(cfg Config, sender string) (Config, error) {
	if !safeName.MatchString(sender) {
		return Config{}, fmt.Errorf("invalid SmokePing sender name %q", sender)
	}
	return selectTargets(cfg, func(target Target) bool { return SenderAssigned(target.Slaves, sender) },
		fmt.Sprintf("SmokePing sender %q has no assigned targets", sender))
}

func selectTargets(cfg Config, include func(Target) bool, emptyError string) (Config, error) {
	var selected []Target
	var comparisons []ComparisonTarget
	required := make(map[string]bool)
	keptNodes := make(map[string]bool)
	selectedNodes := make(map[string]bool)
	keepPath := func(path string) {
		selectedNodes[path] = true
		for path != "" {
			keptNodes[path] = true
			index := strings.LastIndexByte(path, '/')
			if index < 0 {
				break
			}
			path = path[:index]
		}
	}
	for _, comparison := range cfg.Comparisons {
		if include(Target{Path: comparison.Path}) {
			comparisons = append(comparisons, comparison)
			keepPath(comparison.Path)
			for _, reference := range comparison.References {
				required[reference.Path] = true
			}
		}
	}
	for _, target := range cfg.Targets {
		if !include(target) && !required[target.Path] {
			continue
		}
		selected = append(selected, target)
		keepPath(target.Path)
	}
	if len(selected) == 0 {
		return Config{}, fmt.Errorf("%s", emptyError)
	}
	var nodes []TargetNode
	for _, node := range cfg.TargetNodes {
		if keptNodes[node.Path] {
			node.Measured = selectedNodes[node.Path]
			nodes = append(nodes, node)
		}
	}
	cfg.Hierarchies = append([]TargetHierarchy(nil), cfg.Hierarchies...)
	for i := range cfg.Hierarchies {
		hierarchy := &cfg.Hierarchies[i]
		needed := make(map[string]bool)
		for _, node := range hierarchy.Nodes {
			if node.RealPath != "" && keptNodes[node.RealPath] {
				for name := node.Path; name != ""; {
					needed[name] = true
					index := strings.LastIndexByte(name, '/')
					if index < 0 {
						break
					}
					name = name[:index]
				}
			}
		}
		var filtered []HierarchyNode
		for _, node := range hierarchy.Nodes {
			if needed[node.Path] {
				node.Measured = node.Measured && selectedNodes[node.RealPath]
				filtered = append(filtered, node)
			}
		}
		hierarchy.Nodes = filtered
	}
	cfg.Targets, cfg.TargetNodes, cfg.Comparisons = selected, nodes, comparisons
	cfg.CertificateWatches = certificateWatchesFromTargets(selected)
	return cfg, nil
}

func certificateWatchesFromTargets(targets []Target) []CertificateWatchTarget {
	var watches []CertificateWatchTarget
	for _, target := range targets {
		if target.CertificateWatch != nil {
			watches = append(watches, *target.CertificateWatch)
		}
	}
	return watches
}
