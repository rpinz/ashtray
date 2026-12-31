package app

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/web"
)

func registerArchivedSmokeSenders(ctx context.Context, cfg *Config, outputs map[string]remoteSmokeOutput) error {
	if cfg.DashboardOutput == "" {
		return nil
	}
	labels := make(map[string]string, len(cfg.Targets))
	friendlyNames := make(map[string]string, len(cfg.Targets))
	for _, target := range cfg.Targets {
		labels[target.Source] = target.Name
		friendlyNames[target.Source] = target.FriendlyName
	}
	var sources []string
	for source := range cfg.SmokeTargetSlaves {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	for _, source := range sources {
		target := cfg.SmokeTargets[source]
		for _, sender := range cfg.SmokeTargetSlaves[source] {
			remoteSource := source + "~" + sender
			if _, exists := outputs[remoteSource]; exists {
				continue
			}
			store, ok := cfg.SmokeRRD["rrd_"+source]
			if !ok || !strings.HasSuffix(store.Filename, ".rrd") {
				return fmt.Errorf("SmokePing sender archive target %q has no matching RRD", target.Path)
			}
			filename := strings.NewReplacer("{{", "{", "}}", "}").Replace(strings.TrimSuffix(store.Filename, ".rrd"))
			store.Filename = filename + "~" + sender + ".rrd"
			output, err := rrd.NewSmoke(ctx, store)
			if err != nil {
				return fmt.Errorf("SmokePing sender archive %q target %q: %w", sender, target.Path, err)
			}
			native := cfg.SmokeNativeSlaves[sender]
			label := native.DisplayName
			if label == "" {
				label = sender
			}
			outputs[remoteSource] = remoteSmokeOutput{filename: store.Filename, source: source, sender: label, location: native.Location, store: output}
			name := labels[source] + " [" + label + "]"
			color := ""
			if native.Color != "" {
				color = "#" + native.Color
			}
			cfg.Targets = append(cfg.Targets, web.Target{Source: remoteSource, Host: target.Host, Name: name, FriendlyName: friendlyNames[source], Color: color, Groups: []string{"targets"}})
			cfg.GroupPlots = append(cfg.GroupPlots, web.GroupPlot{Source: remoteSource, Name: "targets", DisplayName: name, Field: "median", Presentation: &web.GraphPresentation{FormatY: "ms"}})
		}
	}
	return nil
}
