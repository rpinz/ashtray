package app

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/rpinz/ashtray/internal/web"
)

var targetColor = regexp.MustCompile(`^(?:[a-zA-Z]+|#[[:xdigit:]]{3}|#[[:xdigit:]]{4}|#[[:xdigit:]]{6}|#[[:xdigit:]]{8})$`)

func targetDetails(source, host, group string, node map[string]any) (web.Target, error) {
	target := web.Target{Source: source, Host: host}
	if group != "" {
		target.Groups = []string{group}
	}
	if value, ok := node["name"]; ok {
		var valid bool
		target.Name, valid = value.(string)
		if !valid {
			return target, fmt.Errorf("target %q: name must be a string", host)
		}
	}
	if value, ok := node["color"]; ok {
		var valid bool
		target.Color, valid = value.(string)
		if !valid || !targetColor.MatchString(target.Color) {
			return target, fmt.Errorf("target %q: unsupported color %v", host, value)
		}
	}
	if group != "" {
		target.GroupDetails = map[string]web.TargetDisplay{group: {Name: target.Name, Color: target.Color}}
	}
	return target, nil
}

type probeGroup struct {
	name string
	data map[string]any
}

func probeGroups(config map[string]any) ([]probeGroup, error) {
	var groups []probeGroup
	indices := make(map[string]int)
	var keys []string
	for key := range config {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if node, ok := config[key].(map[string]any); ok {
			if _, ok := node["hosts"]; ok {
				indices[key] = len(groups)
				groups = append(groups, probeGroup{key, node})
			}
		}
	}
	if value, exists := config["groups"]; exists {
		list, ok := value.([]any)
		if !ok {
			return nil, fmt.Errorf("groups must be a list")
		}
		for _, value := range list {
			node, ok := value.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("invalid group")
			}
			name, _ := node["name"].(string)
			if index, exists := indices[name]; name != "" && exists {
				groups[index].data = node
			} else {
				if name != "" {
					indices[name] = len(groups)
				}
				groups = append(groups, probeGroup{name, node})
			}
		}
	}
	return groups, nil
}

func probeTargets(source string, config map[string]any) ([]web.Target, error) {
	groups, err := probeGroups(config)
	if err != nil {
		return nil, err
	}
	var targets []web.Target
	indices := make(map[string]int)
	for _, g := range groups {
		rows, ok := g.data["hosts"].([]any)
		if !ok {
			return nil, fmt.Errorf("group hosts must be a list")
		}
		for _, value := range rows {
			host, ok := value.(string)
			var details map[string]any
			if !ok {
				details, ok = value.(map[string]any)
				if ok {
					host, ok = details["host"].(string)
				}
			}
			if !ok || host == "" {
				return nil, fmt.Errorf("host must be a string or have a host field")
			}
			target, err := targetDetails(source, host, g.name, details)
			if err != nil {
				return nil, err
			}
			if index, exists := indices[host]; exists {
				mergeTargetMetadata(&targets[index], target)
			} else {
				indices[host] = len(targets)
				targets = append(targets, target)
			}
		}
	}
	return targets, nil
}

func containsGroup(groups []string, group string) bool {
	for _, value := range groups {
		if value == group {
			return true
		}
	}
	return false
}

func mergeTargetMetadata(current *web.Target, target web.Target) {
	if current.Name == "" {
		current.Name = target.Name
	}
	if current.Color == "" {
		current.Color = target.Color
	}
	if current.GroupDetails == nil {
		current.GroupDetails = make(map[string]web.TargetDisplay)
	}
	for _, group := range target.Groups {
		if !containsGroup(current.Groups, group) {
			current.Groups = append(current.Groups, group)
		}
		display, exists := target.GroupDetails[group]
		if !exists {
			display = web.TargetDisplay{Name: target.Name, Color: target.Color}
		}
		current.GroupDetails[group] = display
	}
}

// Probe-created groups replace configured graphsrv groups of the same name.
func mergeConfiguredTargets(probeTargets, configured []web.Target, overridden map[graphGroup]bool) []web.Target {
	result := append([]web.Target(nil), probeTargets...)
	indices := make(map[[2]string]int, len(result))
	for i, target := range result {
		result[i].Groups = append([]string(nil), target.Groups...)
		if target.GroupDetails != nil {
			result[i].GroupDetails = make(map[string]web.TargetDisplay, len(target.GroupDetails))
			for group, details := range target.GroupDetails {
				result[i].GroupDetails[group] = details
			}
		}
		indices[[2]string{target.Source, target.Host}] = i
	}
	for _, target := range configured {
		var groups []string
		for _, group := range target.Groups {
			if !overridden[graphGroup{target.Source, group}] {
				groups = append(groups, group)
			}
		}
		if len(groups) == 0 {
			continue
		}
		target.Groups = groups
		key := [2]string{target.Source, target.Host}
		if index, exists := indices[key]; exists {
			mergeTargetMetadata(&result[index], target)
		} else {
			indices[key] = len(result)
			result = append(result, target)
		}
	}
	return result
}

func distributedTargets(apps map[string]any) ([]web.Target, error) {
	graphsrv, _ := apps["graphsrv"].(map[string]any)
	groups, ok := graphsrv["groups"].(map[string]any)
	if !ok {
		if graphsrv["groups"] != nil {
			return nil, fmt.Errorf("graphsrv groups must be a mapping")
		}
		return nil, nil
	}
	var targets []web.Target
	sortedKeys := func(values map[string]any) []string {
		keys := make([]string, 0, len(values))
		for key := range values {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		return keys
	}
	for _, source := range sortedKeys(groups) {
		value := groups[source]
		sourceGroups, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("graphsrv source %q must be a mapping", source)
		}
		for _, groupName := range sortedKeys(sourceGroups) {
			if groupName == "config" {
				continue
			}
			value := sourceGroups[groupName]
			hosts, ok := value.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("graphsrv group %q must be a mapping", groupName)
			}
			for _, host := range sortedKeys(hosts) {
				value := hosts[host]
				details, ok := value.(map[string]any)
				if !ok {
					return nil, fmt.Errorf("graphsrv host %q must be a mapping", host)
				}
				target, err := targetDetails(source, host, groupName, details)
				if err != nil {
					return nil, err
				}
				found := false
				for i := range targets {
					if targets[i].Source == source && targets[i].Host == host {
						mergeTargetMetadata(&targets[i], target)
						found = true
						break
					}
				}
				if !found {
					targets = append(targets, target)
				}
			}
		}
	}
	for i := range targets {
		sort.Strings(targets[i].Groups)
	}
	return targets, nil
}

func manualTarget(config map[string]any) (*web.Target, error) {
	value, exists := config["group"]
	if !exists {
		return nil, nil
	}
	group, ok := value.(string)
	if !ok {
		return nil, fmt.Errorf("group must be source.group")
	}
	source, name, found := strings.Cut(group, ".")
	if !found || source == "" || name == "" || strings.Contains(name, ".") {
		return nil, fmt.Errorf("group must be source.group")
	}
	field := "host"
	if value, exists := config["group_field"]; exists {
		field, ok = value.(string)
		if !ok || field == "" {
			return nil, fmt.Errorf("group_field must be a nonempty string")
		}
	}
	host, ok := config[field].(string)
	if !ok || host == "" {
		return nil, fmt.Errorf("group field %q must be a nonempty string", field)
	}
	return &web.Target{Source: source, Host: host, Groups: []string{name}}, nil
}
