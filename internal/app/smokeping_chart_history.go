package app

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/timeseries"
	"github.com/rpinz/ashtray/internal/web"
)

func restoreSmokeChartHistory(ctx context.Context, dashboard *web.Dashboard, cfg Config, local map[string]*rrd.SmokeOutput, remote map[string]remoteSmokeOutput) error {
	if len(cfg.SmokeCharts) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var samples []message.Message
	read := func(source, host, filename string, store *rrd.SmokeOutput) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("restore native chart history: %w", err)
		}
		timestamp, values, exists, err := store.LastRaw(ctx, filename)
		if err == nil && !exists {
			return nil
		}
		if err == nil {
			var sample message.Message
			sample, err = smokeping.LiveMessage(source, host, timestamp, values)
			if err == nil {
				samples = append(samples, sample)
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("restore native chart history: %w", ctx.Err())
			}
			logging.Printf("ashtray.smokeping", "WARNING", "persisted chart target %q cannot be ranked: %v", source, err)
		}
		return nil
	}
	sources := make([]string, 0, len(cfg.SmokeTargets))
	for source := range cfg.SmokeTargets {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	for _, source := range sources {
		store := local["rrd_"+source]
		if store == nil {
			continue
		}
		target := cfg.SmokeTargets[source]
		filename, err := timeseries.Filename(cfg.SmokeRRD["rrd_"+source].Filename, "", message.Message{Type: "fping", Source: source}, map[string]any{"host": target.Host})
		if err != nil {
			return fmt.Errorf("persisted chart target %q filename: %w", source, err)
		}
		if err := read(source, target.Host, filename, store); err != nil {
			return err
		}
	}
	sources = sources[:0]
	for source := range remote {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	for _, source := range sources {
		output := remote[source]
		if err := read(source, cfg.SmokeTargets[output.source].Host, output.filename, output.store); err != nil {
			return err
		}
	}
	return dashboard.ConfigureSmokeChartHistory(samples)
}
