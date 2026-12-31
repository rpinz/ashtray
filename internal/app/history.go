package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/timeseries"
	"github.com/rpinz/ashtray/internal/web"
	"github.com/rpinz/ashtray/internal/whisper"
)

func historyBounds(from string) (int64, int64, error) {
	var duration time.Duration
	switch from {
	case "-1h":
		duration = time.Hour
	case "-1d":
		duration = 24 * time.Hour
	case "-7d":
		duration = 7 * 24 * time.Hour
	default:
		return 0, 0, fmt.Errorf("unsupported history range %q", from)
	}
	now := time.Now().Unix()
	return now - int64(duration/time.Second), now, nil
}

type remoteSmokeOutput struct {
	filename, source, sender, location string
	store                              *rrd.SmokeOutput
	freshness                          *smokeping.SenderFreshness
}

func configureHistory(dashboard *web.Dashboard, cfg Config, whisperOutputs map[string]*whisper.Output, rrdOutputs map[string]*rrd.Output, smokeOutputs map[string]*rrd.SmokeOutput, remoteOutputs map[string]remoteSmokeOutput) {
	types := make(map[string]string)
	for _, probe := range cfg.Probes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeDNSProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeSendEmailProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeQstatProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeSipSakProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeIRTTProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeNFSProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeAnotherDNSProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeAnotherSSHProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeSSHProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeEchoPingProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeCurlProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeWebProxyFilterProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeTCPProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.SmokeTraceroutePingProbes {
		types[probe.Name] = "fping"
	}
	for _, probe := range cfg.LogProbes {
		types[probe.Name] = "logparse"
	}
	for _, probe := range cfg.CommandProbes {
		types[probe.Name] = "command"
	}
	type historyOutput struct {
		filename      string
		emptyField    bool
		endOfInterval bool
		fetch         func(context.Context, string, string) (timeseries.Series, error)
	}
	outputs := make(map[string]map[string]historyOutput)
	fields := make(map[string]map[string]bool)
	type smokeHistoryOutput struct {
		filename string
		store    *rrd.SmokeOutput
		fixed    bool
	}
	smokeHistory := make(map[string]smokeHistoryOutput)
	smokeSources := make(map[string]bool)
	register := func(source, field string, output historyOutput) {
		if outputs[source] == nil {
			outputs[source] = make(map[string]historyOutput)
			fields[source] = make(map[string]bool)
		}
		if _, duplicate := outputs[source][field]; duplicate {
			fields[source][field] = false
			logging.Printf("vodka", "WARNING", "historical data %q %q: multiple history outputs configured", source, field)
			return
		}
		outputs[source][field] = output
		fields[source][field] = true
	}
	registerSmoke := func(source string, scfg rrd.SmokeConfig, store *rrd.SmokeOutput) {
		average := false
		for _, archive := range scfg.Archives {
			average = average || strings.HasPrefix(strings.ToUpper(archive), "RRA:AVERAGE:")
		}
		if !average {
			return
		}
		if _, duplicate := smokeHistory[source]; duplicate {
			smokeSources[source] = false
			logging.Printf("vodka", "WARNING", "historical smoke data %q: multiple history outputs configured", source)
		} else {
			smokeHistory[source] = smokeHistoryOutput{filename: scfg.Filename, store: store}
			smokeSources[source] = true
		}
		for _, field := range []string{"median", "loss"} {
			field := field
			register(source, field, historyOutput{filename: scfg.Filename, emptyField: true, endOfInterval: true, fetch: func(ctx context.Context, filename, from string) (timeseries.Series, error) {
				start, end, err := historyBounds(from)
				if err != nil {
					return timeseries.Series{}, err
				}
				return store.Get(ctx, filename, field, start, end)
			}})
		}
	}
	for source, names := range cfg.ProbeOutputs {
		if types[source] == "" {
			continue
		}
		for _, name := range names {
			if store, ok := smokeOutputs[name]; ok {
				scfg := cfg.SmokeRRD[name]
				registerSmoke(source, scfg, store)
				continue
			}
			var output historyOutput
			field := ""
			if graphite, ok := cfg.Graphite[name]; ok {
				output = historyOutput{filename: graphite.Filename, fetch: graphite.Get}
				field = graphite.Field
			} else if store, ok := whisperOutputs[name]; ok {
				wcfg := cfg.Whisper[name]
				field = wcfg.Field
				output.filename = wcfg.Filename
				output.fetch = func(ctx context.Context, filename, from string) (timeseries.Series, error) {
					if err := ctx.Err(); err != nil {
						return timeseries.Series{}, err
					}
					start, end, err := historyBounds(from)
					if err != nil {
						return timeseries.Series{}, err
					}
					return store.Get(filename, start, end)
				}
			} else if store, ok := rrdOutputs[name]; ok {
				rcfg := cfg.RRD[name]
				average := false
				for _, archive := range rcfg.Archives {
					average = average || strings.HasPrefix(strings.ToUpper(archive), "RRA:AVERAGE:")
				}
				if len(rcfg.DataSources) != 1 || !average {
					continue
				}
				field = rcfg.Field
				output.filename = rcfg.Filename
				output.endOfInterval = true
				output.fetch = func(ctx context.Context, filename, from string) (timeseries.Series, error) {
					start, end, err := historyBounds(from)
					if err != nil {
						return timeseries.Series{}, err
					}
					return store.Get(ctx, filename, start, end)
				}
			} else {
				continue
			}
			register(source, field, output)
		}
	}
	for source := range cfg.SmokeTargets {
		if types[source] != "" {
			continue
		}
		name := "rrd_" + source
		if store := smokeOutputs[name]; store != nil {
			types[source] = "fping"
			registerSmoke(source, cfg.SmokeRRD[name], store)
		}
	}
	var remoteTargets []web.RemoteSmokeTarget
	for remoteSource, output := range remoteOutputs {
		source := output.source
		target := cfg.SmokeTargets[source]
		scfg := cfg.SmokeRRD["rrd_"+source]
		average := false
		for _, archive := range scfg.Archives {
			average = average || strings.HasPrefix(strings.ToUpper(archive), "RRA:AVERAGE:")
		}
		if average {
			smokeHistory[remoteSource] = smokeHistoryOutput{filename: output.filename, store: output.store, fixed: true}
			smokeSources[remoteSource] = true
		}
		remoteTargets = append(remoteTargets, web.RemoteSmokeTarget{
			Source: remoteSource, LocalSource: source, Host: target.Host, Sender: output.sender, Location: output.location, History: average,
			SenderIdentity: smokeArchiveSenderIdentity(remoteSource, source),
			Freshness:      output.freshness,
		})
	}
	sort.Slice(remoteTargets, func(i, j int) bool {
		if remoteTargets[i].LocalSource == remoteTargets[j].LocalSource {
			if remoteTargets[i].Sender == remoteTargets[j].Sender {
				return remoteTargets[i].Source < remoteTargets[j].Source
			}
			return remoteTargets[i].Sender < remoteTargets[j].Sender
		}
		return remoteTargets[i].LocalSource < remoteTargets[j].LocalSource
	})
	dashboard.ConfigureRemoteSmokeTargets(remoteTargets)
	nativeHosts := make(map[string]string, len(cfg.SmokeTargets))
	for source, target := range cfg.SmokeTargets {
		nativeHosts[source] = target.Host
	}
	dashboard.ConfigureSmokeHistoryHosts(nativeHosts)
	dashboard.ConfigureHistory(fields, func(ctx context.Context, source, host, field, from string, row map[string]any) (web.HistorySeries, error) {
		output := outputs[source][field]
		filenameField := field
		if output.emptyField {
			filenameField = ""
		}
		filename, err := timeseries.Filename(output.filename, filenameField, message.Message{Type: types[source], Source: source}, row)
		if err != nil {
			return web.HistorySeries{}, err
		}
		series, err := output.fetch(ctx, filename, from)
		if err != nil {
			return web.HistorySeries{}, err
		}
		offset := int64(0)
		if output.endOfInterval {
			offset = series.Step
		}
		return web.HistorySeries{From: series.From, Until: series.Until, Step: series.Step, SampleOffset: offset, Values: series.Values}, nil
	})
	dashboard.ConfigureSmokeHistoryPresentation(cfg.SmokeDetailRanges, cfg.SmokeDetailWidth, cfg.SmokeDetailHeight)
	dashboard.ConfigureSmokeDetailMaxRTT(cfg.SmokeDetailMaxRTT)
	dashboard.ConfigureSmokeDetailLogarithmic(cfg.SmokeDetailLogarithmic)
	dashboard.ConfigureSmokeUnisonTolerance(cfg.SmokeUnisonTolerance)
	dashboard.ConfigureSmokeOverviewPresentation(cfg.SmokeOverviewRange, cfg.SmokeOverviewWidth, cfg.SmokeOverviewHeight)
	dashboard.ConfigureSmokeOverviewMaxRTT(cfg.SmokeOverviewMaxRTT)
	dashboard.ConfigureSmokeOverviewMedianColor(cfg.SmokeOverviewMedianColor)
	dashboard.ConfigureSmokeMultihostColors(cfg.SmokeMultihostColors)
	dashboard.ConfigureSmokeCaptionFormats(cfg.SmokeOverviewTimeFormat, cfg.SmokeDetailTimeFormat)
	dashboard.ConfigureSmokeNoDataColor(cfg.SmokeDetailNoDataColor)
	dashboard.ConfigureSmokeLossBackground(cfg.SmokeDetailLossBackground)
	dashboard.ConfigureSmokeGraphColors(cfg.SmokeGraphTextColor, cfg.SmokeGraphBorderColor, cfg.SmokeGraphBackgroundColor, cfg.SmokeGraphNoBorders)
	dashboard.ConfigureSmokeLossColors(cfg.SmokeDetailLossColors)
	dashboard.ConfigureSmokeUptimeColors(cfg.SmokeDetailUptimeColors)
	dynamicFiles := make(map[string]string)
	for source, target := range cfg.SmokeTargets {
		if _, dynamic := cfg.SmokeDynamicTargets[target.Path]; dynamic {
			dynamicFiles[source] = filepath.Join(cfg.SmokeDynamicDir, filepath.FromSlash(target.Path)+".adr")
		}
	}
	fetchSmoke := func(ctx context.Context, source, host, from string, end int64, row map[string]any, width int, overview, detail bool) (web.SmokeHistorySeries, error) {
		output := smokeHistory[source]
		filename := output.filename
		if !output.fixed {
			var err error
			filename, err = timeseries.Filename(filename, "", message.Message{Type: types[source], Source: source}, row)
			if err != nil {
				return web.SmokeHistorySeries{}, err
			}
		}
		if !strings.HasPrefix(from, "-") {
			return web.SmokeHistorySeries{}, fmt.Errorf("invalid smoke history range %q", from)
		}
		duration, err := smokeping.ParseDetailRange(strings.TrimPrefix(from, "-"))
		if err != nil {
			return web.SmokeHistorySeries{}, err
		}
		if end == 0 {
			end = time.Now().Unix()
		}
		start := end - int64(duration/time.Second)
		var series rrd.SmokeHistory
		if width > 0 && overview {
			series, err = output.store.GetSmokeForWidth(ctx, filename, start, end, width)
		} else if width >= 10 && detail {
			series, err = output.store.GetSmokeDetailForWidth(ctx, filename, start, end, width)
		} else if width >= 10 {
			series, err = output.store.GetSmokePlotForWidth(ctx, filename, start, end, width)
		} else {
			series, err = output.store.GetSmoke(ctx, filename, start, end)
		}
		if err != nil {
			return web.SmokeHistorySeries{}, err
		}
		result := web.SmokeHistorySeries{From: series.From, Until: series.Until, Step: series.Step}
		for _, point := range series.Points {
			result.Points = append(result.Points, web.SmokeHistoryPoint{Uptime: point.Uptime, Loss: point.Loss, Median: point.Median, Pings: point.Pings})
		}
		if detail && dynamicFiles[source] != "" {
			info, err := os.Stat(dynamicFiles[source])
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return web.SmokeHistorySeries{}, fmt.Errorf("inspect dynamic address file: %w", err)
			}
			result.UptimeAvailable = err == nil && info.Mode().IsRegular()
		}
		if detail && width >= 10 {
			original, err := output.store.GetSmoke(ctx, filename, start, end)
			if err != nil {
				return web.SmokeHistorySeries{}, err
			}
			result.StatisticsFrom, result.StatisticsStep = original.From, original.Step
			result.StatisticsPoints = make([]web.SmokeHistoryPoint, 0, len(original.Points))
			for _, point := range original.Points {
				result.StatisticsPoints = append(result.StatisticsPoints, web.SmokeHistoryPoint{
					Loss: point.Loss, Median: point.Median,
				})
			}
		}
		if series.GraphStats != nil {
			stats := series.GraphStats
			result.GraphStats = &web.SmokeGraphStatistics{
				MedianAverage: stats.MedianAverage, ReplyDeviationAverage: stats.ReplyDeviationAverage,
			}
		}
		if series.DetailStats != nil {
			stats := series.DetailStats
			result.DetailStats = &web.SmokeDetailStatistics{
				MedianAverage: stats.MedianAverage, MedianMinimum: stats.MedianMinimum,
				MedianMaximum: stats.MedianMaximum, MedianLast: stats.MedianLast,
				LossAverage: stats.LossAverage, LossMinimum: stats.LossMinimum,
				LossMaximum: stats.LossMaximum, LossLast: stats.LossLast,
				UptimeLast: stats.UptimeLast,
			}
		}
		return result, nil
	}
	dashboard.ConfigureSmokeHistory(smokeSources, func(ctx context.Context, source, host, from string, end int64, row map[string]any) (web.SmokeHistorySeries, error) {
		return fetchSmoke(ctx, source, host, from, end, row, 0, false, false)
	})
	dashboard.ConfigureSmokeDetailHistory(func(ctx context.Context, source, host, from string, end int64, row map[string]any) (web.SmokeHistorySeries, error) {
		return fetchSmoke(ctx, source, host, from, end, row, cfg.SmokeDetailWidth, false, true)
	})
	dashboard.ConfigureSmokePlotHistory(func(ctx context.Context, source, host, from string, end int64, row map[string]any, width int) (web.SmokeHistorySeries, error) {
		return fetchSmoke(ctx, source, host, from, end, row, width, false, false)
	})
	dashboard.ConfigureSmokeOverviewHistory(func(ctx context.Context, source, host, from string, end int64, row map[string]any, width int) (web.SmokeHistorySeries, error) {
		return fetchSmoke(ctx, source, host, from, end, row, width, true, false)
	})
}
