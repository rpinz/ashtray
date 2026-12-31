package web

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"math"
	"net/http"
	"sort"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/smokeping"
)

// ConfigureSmokeOverviewPresentation sets the native overview graph dimensions and range.
func (d *Dashboard) ConfigureSmokeOverviewPresentation(span string, width, height int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.overviewRange, d.overviewWidth, d.overviewHeight = span, width, height
}

// ConfigureSmokeOverviewMaxRTT sets the native overview limit in seconds; zero disables it.
func (d *Dashboard) ConfigureSmokeOverviewMaxRTT(seconds float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.overviewMaxRTT = seconds
}

func limitOverviewPoints(points []SmokeHistoryPoint, maxRTT float64) []SmokeHistoryPoint {
	if maxRTT <= 0 {
		return points
	}
	limited := append([]SmokeHistoryPoint(nil), points...)
	for i := range limited {
		if !math.IsNaN(limited[i].Median) && limited[i].Median > maxRTT*1000 {
			limited[i].Median = math.NaN()
			limited[i].Pings = make([]float64, len(points[i].Pings))
			for j := range limited[i].Pings {
				limited[i].Pings[j] = math.NaN()
			}
		}
	}
	return limited
}

// ConfigureSmokeOverviewMedianColor sets the local native overview median color.
func (d *Dashboard) ConfigureSmokeOverviewMedianColor(color *[3]byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.overviewMedianColor = ""
	if color != nil {
		d.overviewMedianColor = fmt.Sprintf("#%02x%02x%02x", color[0], color[1], color[2])
	}
}

// overviewGroups adds only unambiguous native and assigned-sender targets.
func (d *Dashboard) overviewGroups() []groupChart {
	groups := d.groupChartsWithOptions("", nil, false, nil, true)
	type groupKey struct{ source, name string }
	type candidate struct {
		host        string
		inspect     GroupPlot
		count       int
		medianColor string
	}
	candidates := make(map[groupKey]candidate)
	d.mu.RLock()
	for key, target := range d.labels {
		for _, name := range target.Groups {
			group := groupKey{key.source, name}
			c := candidates[group]
			c.count++
			c.host = key.host
			c.inspect = d.groupInspect[key.source][name]
			c.medianColor = target.Color
			candidates[group] = c
		}
	}
	for key, c := range candidates {
		remote, isRemote := d.remoteSmoke[targetKey{source: key.source, host: c.host}]
		fixed := d.smokeHosts[key.source] == c.host && c.host != ""
		if c.count != 1 || d.smokeHistory == nil || !d.smokeSources[key.source] ||
			(!fixed && !(isRemote && remote.History)) || d.groupFields[key.source][key.name] != "median" ||
			d.groupKinds[key.source][key.name] == "mtr" {
			delete(candidates, key)
			continue
		}
		if !isRemote {
			c.medianColor = d.overviewMedianColor
		}
		candidates[key] = c
	}
	span, width, height, colors := d.overviewRange, d.overviewWidth, d.overviewHeight, d.smokeGraphColors
	d.mu.RUnlock()
	if span == "" {
		span = "1h"
	}
	for i := range groups {
		group := &groups[i]
		key := groupKey{group.Source, group.Name}
		c, ok := candidates[key]
		if !ok {
			continue
		}
		delete(candidates, key)
		if len(group.Series) > 1 || (len(group.Series) == 1 && (group.Series[0].Host != c.host || group.Series[0].Metric != "")) {
			continue
		}
		group.HistoryHost = c.host
		group.GraphColors = colors
		group.OverviewMedianColor = c.medianColor
		group.HistoryID = base64.RawURLEncoding.EncodeToString([]byte(key.source + "\x00" + key.name))
		group.HistoryRange, group.HistoryWidth, group.HistoryHeight = span, width, height
	}
	for key, c := range candidates {
		groups = append(groups, groupChart{
			Source: key.source, Name: key.name, DisplayName: c.inspect.DisplayName, Field: "median",
			DisableInspect: c.inspect.DisableInspect, InspectLayout: c.inspect.InspectLayout,
			HistoryHost: c.host, HistoryID: base64.RawURLEncoding.EncodeToString([]byte(key.source + "\x00" + key.name)),
			HistoryRange: span, HistoryWidth: width, HistoryHeight: height,
			OverviewMedianColor: c.medianColor,
			GraphColors:         colors,
		})
	}
	d.mu.RLock()
	for _, comparison := range d.smokeComparisons {
		groups = append(groups, groupChart{Source: comparison.Source, Name: comparison.Group, DisplayName: comparison.Label, Kind: "comparison",
			HistoryID: base64.RawURLEncoding.EncodeToString([]byte(comparison.Source + "\x00" + comparison.Group))})
	}
	for _, comparison := range d.smokeDualStack {
		if d.validateSmokeDualStackMember(comparison.IPv4, 4) != nil ||
			d.validateSmokeDualStackMember(comparison.IPv6, 6) != nil {
			continue
		}
		groups = append(groups, groupChart{
			Source: comparison.Source, Name: comparison.Group, DisplayName: comparison.Label,
			Kind: "dualstack", DisableInspect: true,
		})
	}
	d.mu.RUnlock()
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Source == groups[j].Source {
			return groups[i].Name < groups[j].Name
		}
		return groups[i].Source < groups[j].Source
	})
	return groups
}

func (d *Dashboard) renderSmokeOverview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	source, name := r.URL.Query().Get("source"), r.URL.Query().Get("group")
	var chart groupChart
	found := false
	for _, candidate := range d.overviewGroups() {
		if candidate.Source == source && candidate.Name == name && candidate.HistoryHost != "" {
			chart, found = candidate, true
			break
		}
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	chart.Hierarchy = r.URL.Query().Get("hierarchy")
	d.mu.RLock()
	fetch := d.smokeHistory
	overviewFetch := d.smokeOverviewHistory
	captionFormat := d.overviewTimeFormat
	maxRTT := d.overviewMaxRTT
	d.mu.RUnlock()
	if fetch == nil {
		http.NotFound(w, r)
		return
	}
	if captionFormat != "" {
		var err error
		chart.OverviewCaption, err = smokeping.FormatPresentationTime(captionFormat, time.Now().UTC())
		if err != nil {
			logging.Printf("vodka", "ERROR", "invalid overview caption format: %v", err)
			http.Error(w, "invalid configured overview caption", http.StatusInternalServerError)
			return
		}
	}
	var series SmokeHistorySeries
	var err error
	if overviewFetch != nil && chart.HistoryWidth > 0 {
		series, err = overviewFetch(r.Context(), source, chart.HistoryHost, "-"+chart.HistoryRange, 0, map[string]any{"host": chart.HistoryHost}, chart.HistoryWidth)
	} else {
		series, err = fetch(r.Context(), source, chart.HistoryHost, "-"+chart.HistoryRange, 0, map[string]any{"host": chart.HistoryHost})
	}
	displayPoints := series.Points
	scale := 1.0
	if err == nil {
		var columns []smokeColumn
		var valid bool
		_, valid = smokeHistoryChart(series.Points)
		if valid && maxRTT > 0 {
			displayPoints = limitOverviewPoints(series.Points, maxRTT)
		}
		if valid {
			columns, scale, valid = smokeOverviewColumns(displayPoints)
		}
		if !valid || series.Step <= 0 || series.Until < series.From {
			err = fmt.Errorf("invalid historical data")
		} else {
			var ticks []smokeTimeTick
			ticks, valid = smokeTimeTicks(series)
			if !valid {
				err = fmt.Errorf("invalid historical timestamps")
			} else {
				chart.Smoke, chart.HistoryTicks = columns, ticks
			}
		}
	}
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		logging.Printf("vodka", "ERROR", "overview history %q %q: %v", source, chart.HistoryHost, err)
		chart.HistoryNotice = "RRD history unavailable; showing live samples."
	} else {
		summary := summarizeSmokeHistory(series.Points, chart.Smoke)
		displaySummary := summarizeSmokeHistory(displayPoints, chart.Smoke)
		summary.setScale(scale)
		hasData := displaySummary.HasMedian
		chart.HistoryLimitEmpty = maxRTT > 0 && summary.HasMedian && !hasData
		chart.Historical, chart.HistoryHasData = true, hasData
		chart.HistorySummary = summary
		chart.OverviewStatistics = summarizeOverviewReplies(series.Points, series.GraphStats)
		chart.SmokeMedianLines = summary.MedianLines
		chart.SmokeOverviewBands = smokeOverviewBands(chart.Smoke)
		chart.Minimum, chart.Maximum = "0.00ms", summary.Maximum+"ms"
		chart.HistoryFrom = time.Unix(series.From, 0).UTC().Format(time.RFC3339)
		chart.HistoryUntil = time.Unix(series.Until, 0).UTC().Format(time.RFC3339)
	}
	var body bytes.Buffer
	if err := templates.ExecuteTemplate(&body, "overview-plot.html", chart); err != nil {
		logging.Printf("vodka", "ERROR", "render overview history: %v", err)
		http.Error(w, "failed to render overview", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
}
