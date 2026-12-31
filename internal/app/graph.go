package app

import (
	"fmt"
	"sort"
	"strings"

	"github.com/rpinz/ashtray/internal/web"
)

type graphGroup struct {
	source, name string
}

func legacyGraphDefinitions(apps map[string]any) map[string]web.GroupPlot {
	graphsrv, _ := apps["graphsrv"].(map[string]any)
	graphs, _ := graphsrv["graphs"].(map[string]any)
	result := make(map[string]web.GroupPlot, len(graphs))
	isolated := map[string]any{"graphsrv": map[string]any{"graphs": graphs}}
	for name := range graphs {
		if name == "" {
			continue
		}
		if node, ok := graphs[name].(map[string]any); ok && node["type"] == "smokestack" {
			plot := web.GroupPlot{GraphName: name, Kind: "smokestack"}
			intervals, err := legacyGraphIntervals(name, node)
			if err != nil {
				plot.LegacyUnsupported = true
			}
			plot.LegacyIntervals = intervals
			for key, value := range node {
				switch key {
				case "type", "sizes_x":
				case "id_field":
					plot.LegacyUnsupported = plot.LegacyUnsupported || (value != "host" && value != "path")
				case "plot_y":
					plot.LegacyUnsupported = plot.LegacyUnsupported || value != "avg"
				case "format_y":
					plot.LegacyUnsupported = plot.LegacyUnsupported || value != "ms"
				default:
					plot.LegacyUnsupported = true
				}
			}
			result[name] = plot
			continue
		}
		plots, _, err := groupPlots(isolated, map[graphGroup]string{{"legacy", name}: name}, nil, nil)
		if err != nil || len(plots) != 1 {
			result[name] = web.GroupPlot{GraphName: name, LegacyUnsupported: true}
			continue
		}
		result[name] = plots[0]
	}
	return result
}

func addGraphReference(refs map[graphGroup]string, source, name string, value any) error {
	graph, ok := value.(string)
	if !ok || graph == "" {
		return fmt.Errorf("default_graph for %s.%s must be a nonempty string", source, name)
	}
	key := graphGroup{source, name}
	if existing, exists := refs[key]; exists && existing != graph {
		return fmt.Errorf("conflicting default_graph settings for %s.%s", source, name)
	}
	refs[key] = graph
	return nil
}

func groupPlots(apps map[string]any, refs map[graphGroup]string, overridden map[graphGroup]bool, targets []web.Target) ([]web.GroupPlot, []string, error) {
	graphsrv, _ := apps["graphsrv"].(map[string]any)
	graphs, _ := graphsrv["graphs"].(map[string]any)
	groups, _ := graphsrv["groups"].(map[string]any)
	for source, value := range groups {
		sourceGroups, _ := value.(map[string]any)
		var config map[string]any
		if value, exists := sourceGroups["config"]; exists {
			var valid bool
			config, valid = value.(map[string]any)
			if !valid {
				return nil, nil, fmt.Errorf("graphsrv source %q config must be a mapping", source)
			}
		}
		if graph, exists := config["default_graph"]; exists {
			for name := range sourceGroups {
				if name != "config" && !overridden[graphGroup{source, name}] {
					if err := addGraphReference(refs, source, name, graph); err != nil {
						return nil, nil, err
					}
				}
			}
		}
	}
	if _, exists := graphs["multitarget"]; exists {
		for _, target := range targets {
			for _, group := range target.Groups {
				key := graphGroup{target.Source, group}
				if _, exists := refs[key]; !exists {
					refs[key] = "multitarget"
				}
			}
		}
	}
	keys := make([]graphGroup, 0, len(refs))
	for key := range refs {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].source == keys[j].source {
			return keys[i].name < keys[j].name
		}
		return keys[i].source < keys[j].source
	})
	var plots []web.GroupPlot
	var warnings []string
	warnedOptions := make(map[string]bool)
	for _, key := range keys {
		name := refs[key]
		node, ok := graphs[name].(map[string]any)
		if !ok {
			return nil, nil, fmt.Errorf("group %s.%s references undefined graph %q", key.source, key.name, name)
		}
		kind, _ := node["type"].(string)
		if kind != "multitarget" && kind != "mtr" {
			warnings = append(warnings, fmt.Sprintf("group %s.%s uses unsupported default graph type %q; displaying preview charts", key.source, key.name, kind))
			continue
		}
		var presentation *web.GraphPresentation
		supported := make(map[string]bool)
		if kind == "multitarget" {
			var err error
			presentation, supported, err = parseGraphPresentation(name, node)
			if err != nil {
				return nil, nil, err
			}
		}
		if !warnedOptions[name] {
			var options []string
			for option := range node {
				if option != "type" && option != "inspect" && option != "inspect_layout" && option != "sizes_x" && !supported[option] && (kind != "multitarget" || option != "plot_y") && (kind != "mtr" || option != "id_field") {
					options = append(options, option)
				}
			}
			sort.Strings(options)
			for _, option := range options {
				warnings = append(warnings, fmt.Sprintf("default graph %q option %q is not yet supported", name, option))
			}
			warnedOptions[name] = true
		}
		legacyEligible := true
		for option, value := range node {
			switch option {
			case "type", "inspect", "inspect_layout", "sizes_x":
			case "id_field":
				legacyEligible = legacyEligible && (value == "host" || (kind == "multitarget" && value == "path"))
			case "plot_y":
				legacyEligible = legacyEligible && kind == "multitarget"
			case "format_y", "popover":
				legacyEligible = legacyEligible && supported[option]
			default:
				legacyEligible = false
			}
		}
		intervals, err := legacyGraphIntervals(name, node)
		if err != nil {
			return nil, nil, err
		}
		plot := web.GroupPlot{Source: key.source, Name: key.name, GraphName: name,
			LegacyUnsupported: !legacyEligible, Presentation: presentation, LegacyIntervals: intervals}
		if value, exists := node["inspect"]; exists {
			switch value := value.(type) {
			case bool:
				plot.DisableInspect = !value
			case string:
				switch strings.ToLower(value) {
				case "yes", "on", "true":
				case "no", "off", "false":
					plot.DisableInspect = true
				default:
					return nil, nil, fmt.Errorf("graph %q: invalid inspect value %q", name, value)
				}
			default:
				return nil, nil, fmt.Errorf("graph %q: invalid inspect value %v", name, value)
			}
		}
		if value, exists := node["inspect_layout"]; exists {
			layout, ok := value.(string)
			if !ok || layout == "" {
				return nil, nil, fmt.Errorf("graph %q: inspect_layout must be a nonempty string", name)
			}
			if layout != "detail" {
				plot.InspectLayout = layout
			}
		}
		if kind == "mtr" {
			if id, exists := node["id_field"]; exists && id != "host" {
				return nil, nil, fmt.Errorf("MTR graph %q requires host id_field", name)
			}
			plot.Kind = "mtr"
			plots = append(plots, plot)
			continue
		}
		field := "avg"
		if value, exists := node["plot_y"]; exists {
			var valid bool
			field, valid = value.(string)
			if !valid || field == "" {
				return nil, nil, fmt.Errorf("graph %q requires a nonempty plot_y", name)
			}
		}
		plot.Field = field
		plots = append(plots, plot)
	}
	return plots, warnings, nil
}

func legacyGraphIntervals(name string, node map[string]any) ([]int, error) {
	value, exists := node["sizes_x"]
	if !exists {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok || len(items) == 0 || len(items) > 16 {
		return nil, fmt.Errorf("graph %q: sizes_x must contain 1 to 16 intervals", name)
	}
	intervals := make([]int, 0, len(items))
	for _, item := range items {
		interval, ok := item.(int)
		if !ok || interval < web.LegacyGraphMinInterval || interval > web.LegacyGraphMaxInterval {
			return nil, fmt.Errorf("graph %q: sizes_x interval must be an integer from %d to %d milliseconds", name, web.LegacyGraphMinInterval, web.LegacyGraphMaxInterval)
		}
		intervals = append(intervals, interval)
	}
	return intervals, nil
}

func parseGraphPresentation(name string, node map[string]any) (*web.GraphPresentation, map[string]bool, error) {
	result := &web.GraphPresentation{FormatY: "ms"}
	supported := make(map[string]bool)
	if value, exists := node["format_y"]; exists {
		format, ok := value.(string)
		if !ok || format == "" {
			return nil, nil, fmt.Errorf("graph %q: format_y must be a nonempty string", name)
		}
		if web.ValidateGraphFormatter(format) == nil {
			result.FormatY = format
			supported["format_y"] = true
		}
	}
	if value, exists := node["popover"]; exists {
		fields, ok := value.([]any)
		if !ok {
			return nil, nil, fmt.Errorf("graph %q: popover must be a list", name)
		}
		result.HasPopover = true
		supported["popover"] = true
		for _, raw := range fields {
			field, ok := raw.(map[string]any)
			if !ok {
				return nil, nil, fmt.Errorf("graph %q: invalid popover field", name)
			}
			detail := web.GraphField{}
			for key, value := range field {
				text, ok := value.(string)
				if !ok {
					return nil, nil, fmt.Errorf("graph %q: invalid popover %s", name, key)
				}
				switch key {
				case "field":
					detail.Field = text
				case "label":
					detail.Label = text
				case "formatter":
					detail.Formatter = text
				default:
					supported["popover"] = false
				}
			}
			if detail.Field == "" {
				return nil, nil, fmt.Errorf("graph %q: popover field must be nonempty", name)
			}
			if web.ValidateGraphFormatter(detail.Formatter) != nil {
				supported["popover"] = false
			}
			result.Popover = append(result.Popover, detail)
		}
		if !supported["popover"] {
			result.Popover = nil
			result.HasPopover = false
		}
	}
	return result, supported, nil
}
