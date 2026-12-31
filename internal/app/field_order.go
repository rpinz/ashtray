package app

import "gopkg.in/yaml.v3"

type orderedFields struct {
	names []string
	valid bool
}

func mergeFieldOrders(base, override orderedFields) orderedFields {
	if !base.valid || !override.valid {
		return orderedFields{}
	}
	result := orderedFields{names: append([]string(nil), base.names...), valid: true}
	seen := make(map[string]bool, len(base.names)+len(override.names))
	for _, name := range base.names {
		seen[name] = true
	}
	for _, name := range override.names {
		if !seen[name] {
			result.names = append(result.names, name)
			seen[name] = true
		}
	}
	return result
}

func (o *orderedFields) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	o.valid = true
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i]
		if key.Tag == "!!merge" || key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
			o.valid = false
			return nil
		}
		o.names = append(o.names, key.Value)
	}
	return nil
}

func logFieldOrders(data []byte) ([]orderedFields, map[string]orderedFields, error) {
	var raw struct {
		Probes []struct {
			Fields orderedFields `yaml:"fields"`
		} `yaml:"probes"`
		Plugins []struct {
			Name   string        `yaml:"name"`
			Fields orderedFields `yaml:"fields"`
		} `yaml:"plugins"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, nil, err
	}
	probes := make([]orderedFields, len(raw.Probes))
	for i, probe := range raw.Probes {
		probes[i] = probe.Fields
	}
	plugins := make(map[string]orderedFields, len(raw.Plugins))
	for _, plugin := range raw.Plugins {
		plugins[plugin.Name] = plugin.Fields
	}
	return probes, plugins, nil
}
