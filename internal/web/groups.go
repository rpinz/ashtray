package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/rpinz/ashtray/internal/logging"
)

type groupSeries struct {
	Host, Metric, Label, Color, Name string
	Lines                            []string
	Points                           []graphPoint
}

type graphPoint struct {
	X, Y, Description string
	Focusable         bool
}

type groupChart struct {
	Source, Name        string
	DisplayName         string
	Field               string
	Kind                string
	HistoryHost         string
	Hierarchy           string
	HistoryID           string
	RefreshID           string
	Refresh             string
	GraphColors         smokeGraphColors
	HistoryRange        string
	OverviewMedianColor string
	OverviewCaption     string
	HistoryWidth        int
	HistoryHeight       int
	HistoryNotice       string
	HistoryFrom         string
	HistoryUntil        string
	HistoryTicks        []smokeTimeTick
	HistorySummary      smokeHistorySummary
	OverviewStatistics  smokeOverviewStatistics
	Historical          bool
	HistoryHasData      bool
	HistoryLimitEmpty   bool
	InspectLayout       string
	DisableInspect      bool
	Minimum, Maximum    string
	ContainsMetric      bool
	Series              []groupSeries
	MTR                 []mtrRoute
	Smoke               []smokeColumn
	SmokeMedianLines    []string
	SmokeOverviewBands  []string
	Axes                graphAxes
}

// groupCharts plots configured targets against a shared time and value scale.
func (d *Dashboard) groupCharts() []groupChart {
	return d.groupChartsForField("")
}

func (d *Dashboard) groupChartsForField(override string) []groupChart {
	return d.groupChartsWithPresentation(override, nil, override != "")
}

func (d *Dashboard) groupChartsWithPresentation(override string, presentation *GraphPresentation, overridePresentation bool) []groupChart {
	return d.groupChartsWithTargets(override, presentation, overridePresentation, nil)
}

func (d *Dashboard) groupChartsWithTargets(override string, presentation *GraphPresentation, overridePresentation bool, selected map[string]bool) []groupChart {
	return d.groupChartsWithOptions(override, presentation, overridePresentation, selected, false)
}

func (d *Dashboard) groupChartsWithOptions(override string, presentation *GraphPresentation, overridePresentation bool, selected map[string]bool, overview bool) []groupChart {
	d.mu.RLock()
	defer d.mu.RUnlock()
	type groupKey struct{ source, name string }
	type target struct {
		host    string
		metric  string
		route   string
		hop     int
		meta    Target
		history []sample
	}
	groups := make(map[groupKey][]target)
	for key := range d.records {
		meta := d.labels[key]
		for _, group := range meta.Groups {
			groups[groupKey{key.source, group}] = nil
		}
	}
	for key := range d.routes {
		meta := d.labels[key]
		for _, group := range meta.Groups {
			groupID := groupKey{key.source, group}
			if _, exists := groups[groupID]; !exists {
				groups[groupID] = nil
			}
		}
	}
	for key, history := range d.targets {
		host := key.host
		metaHost := key.host
		if selected != nil && !selected[host] {
			continue
		}
		hop := 0
		if key.route != "" {
			metaHost = key.route
			hop = history[len(history)-1].hop
			host = fmt.Sprintf("%s / hop %d: %s", key.route, hop+1, key.host)
		}
		meta := d.labels[targetKey{source: key.source, host: metaHost}]
		for _, group := range meta.Groups {
			groupMeta := meta
			if details, ok := meta.GroupDetails[group]; ok {
				groupMeta.Name, groupMeta.Color = details.Name, details.Color
			}
			groupID := groupKey{key.source, group}
			if _, exists := groups[groupID]; !exists {
				groups[groupID] = nil
			}
			field := d.groupFields[key.source][group]
			if override != "" {
				field = override
			}
			if key.metric != "" && field != "" && key.metric != field {
				continue
			}
			groups[groupID] = append(groups[groupID], target{host: host, metric: key.metric, route: key.route, hop: hop, meta: groupMeta, history: history})
		}
	}
	keys := make([]groupKey, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].source == keys[j].source {
			return keys[i].name < keys[j].name
		}
		return keys[i].source < keys[j].source
	})
	charts := make([]groupChart, 0, len(keys))
	for _, key := range keys {
		targets := groups[key]
		field := d.groupFields[key.source][key.name]
		if override != "" {
			field = override
		}
		maxRTT := 0.0
		if overview && d.overviewMaxRTT > 0 && d.smokeSources[key.source] &&
			len(targets) == 1 && targets[0].metric == "" && targets[0].route == "" && field == "median" {
			maxRTT = d.overviewMaxRTT * 1000
		}
		sort.Slice(targets, func(i, j int) bool {
			left, right := targets[i].route, targets[j].route
			if left == "" {
				left = targets[i].host
			}
			if right == "" {
				right = targets[j].host
			}
			if left != right {
				return left < right
			}
			if targets[i].route == targets[j].route && targets[i].route != "" && targets[i].hop != targets[j].hop {
				return targets[i].hop < targets[j].hop
			}
			if targets[i].host != targets[j].host {
				return targets[i].host < targets[j].host
			}
			return targets[i].metric < targets[j].metric
		})
		minTS, maxTS, minValue, maxValue := math.Inf(1), math.Inf(-1), 0.0, 0.0
		hasValues, limitedValues := false, false
		axisLabel := ""
		for _, target := range targets {
			label := graphValueLabel(field, target.metric != "")
			if target.metric != "" && field == "" {
				label = target.metric
			}
			if axisLabel == "" {
				axisLabel = label
			} else if axisLabel != label {
				axisLabel = "Value (mixed metrics)"
			}
			for _, point := range target.history {
				minTS, maxTS = math.Min(minTS, point.ts), math.Max(maxTS, point.ts)
				if value, ok := groupValue(point, target.metric, field); ok {
					if maxRTT > 0 && value > maxRTT {
						limitedValues = true
						continue
					}
					hasValues = true
					minValue = math.Min(minValue, value)
					maxValue = math.Max(maxValue, value)
				}
			}
		}
		if maxValue == minValue {
			maxValue = minValue + 1
		}
		inspect := d.groupInspect[key.source][key.name]
		if overridePresentation {
			inspect.Presentation = presentation
		}
		result := groupChart{Source: key.source, Name: key.name, DisplayName: inspect.DisplayName, Field: field, Kind: d.groupKinds[key.source][key.name], InspectLayout: inspect.InspectLayout, DisableInspect: inspect.DisableInspect, ContainsMetric: field != "" && field != "avg"}
		result.HistoryLimitEmpty = limitedValues && !hasValues
		result.Axes.Label = axisLabel
		if result.Axes.Label == "" {
			result.Axes.Label = graphValueLabel(field, false)
		}
		format := ""
		if inspect.Presentation != nil {
			format = inspect.Presentation.FormatY
		}
		result.Axes.Label = graphFormattedLabel(result.Axes.Label, format)
		result.Axes.Values = graphValueTicks(minValue, maxValue, format, hasValues)
		result.Axes.Times, result.Axes.TimeNotice = graphTimeTicks(minTS, maxTS, len(targets) > 0)
		if inspect.Presentation != nil && inspect.Presentation.FormatY != "" {
			result.Minimum = formatGraphValue(minValue, inspect.Presentation.FormatY)
			result.Maximum = formatGraphValue(maxValue, inspect.Presentation.FormatY)
		}
		result.MTR = d.mtrRoutes(key.source, key.name)
		if d.smokeSources[key.source] && len(targets) == 1 && targets[0].metric == "" && targets[0].route == "" && field == "median" {
			history := append([]sample(nil), targets[0].history...)
			sort.SliceStable(history, func(i, j int) bool { return history[i].ts < history[j].ts })
			result.Smoke = smokeChartLimited(history, maxRTT)
			if len(result.Smoke) != len(history) {
				result.Smoke = nil
			} else {
				for i := range result.Smoke {
					x := 0.0
					if maxTS > minTS {
						x = fraction(history[i].ts, minTS, maxTS) * 300
					}
					result.Smoke[i].X = strconv.FormatFloat(x, 'f', 2, 64)
					result.Smoke[i].LossX = strconv.FormatFloat(math.Max(0, math.Min(298, x-1)), 'f', 2, 64)
				}
				result.SmokeMedianLines = smokeMedianLines(result.Smoke)
			}
			if len(result.Smoke) > 0 {
				maximum := 0.0
				for _, point := range history {
					if value, ok := groupValue(point, "", "median"); maxRTT > 0 && ok && value > maxRTT {
						continue
					}
					maximum = math.Max(maximum, point.max)
				}
				if maximum == 0 {
					maximum = 1
				}
				result.HistorySummary.setScale(maximum)
				result.HistoryTicks = smokeSampleTicks(history, true)
				if inspect.Presentation != nil && inspect.Presentation.FormatY != "" {
					result.Minimum = formatGraphValue(0.0, inspect.Presentation.FormatY)
					result.Maximum = formatGraphValue(maximum, inspect.Presentation.FormatY)
				}
			}
		}
		for i, target := range targets {
			series := groupSeries{Host: target.host, Metric: target.metric, Label: target.meta.Name, Name: target.meta.Name, Color: target.meta.Color}
			if series.Color == "" {
				series.Color = solarizedGraphPalette[i%len(solarizedGraphPalette)]
			}
			if target.route != "" {
				series.Label = target.host
				series.Name = ""
			}
			if series.Label == "" {
				series.Label = target.host
			}
			if target.metric != "" {
				series.Label += " / " + target.metric
				result.ContainsMetric = true
			}
			history := append([]sample(nil), target.history...)
			sort.SliceStable(history, func(i, j int) bool { return history[i].ts < history[j].ts })
			var points []string
			for _, point := range history {
				value, ok := groupValue(point, target.metric, field)
				if !ok || (maxRTT > 0 && value > maxRTT) {
					if len(points) > 0 {
						series.Lines = append(series.Lines, strings.Join(points, " "))
						points = nil
					}
					continue
				}
				x := 0.0
				if maxTS > minTS {
					x = fraction(point.ts, minTS, maxTS) * 300
				}
				y := 95 - fraction(value, minValue, maxValue)*90
				xText, yText := strconv.FormatFloat(x, 'f', 2, 64), strconv.FormatFloat(y, 'f', 2, 64)
				points = append(points, xText+","+yText)
				if inspect.Presentation != nil {
					var data map[string]any
					decoder := json.NewDecoder(bytes.NewReader(point.raw))
					decoder.UseNumber()
					if err := decoder.Decode(&data); err != nil {
						logging.Printf("vodka", "ERROR", "decode graph point %q %q: %v", key.source, target.host, err)
					} else {
						var descriptions []string
						for _, detail := range inspect.Presentation.Popover {
							label := detail.Label
							if label == "" {
								label = detail.Field
							}
							descriptions = append(descriptions, label+": "+formatGraphValue(data[detail.Field], detail.Formatter))
						}
						if !inspect.Presentation.HasPopover {
							descriptions = append(descriptions, series.Label+": "+formatGraphValue(value, inspect.Presentation.FormatY))
						}
						series.Points = append(series.Points, graphPoint{X: xText, Y: yText, Description: strings.Join(descriptions, "\n")})
					}
				}
			}
			if len(points) > 0 {
				series.Lines = append(series.Lines, strings.Join(points, " "))
			}
			if len(series.Points) > 0 {
				series.Points[len(series.Points)-1].Focusable = true
			}
			result.Series = append(result.Series, series)
		}
		charts = append(charts, result)
	}
	return charts
}

func groupValue(point sample, metric, field string) (float64, bool) {
	if metric != "" || field == "" || field == "avg" {
		return point.avg, point.hasLatency
	}
	switch field {
	case "min":
		return point.min, point.hasLatency
	case "max":
		return point.max, point.hasLatency
	case "loss":
		return point.loss, true
	}
	var row map[string]any
	if err := json.Unmarshal(point.raw, &row); err != nil {
		return 0, false
	}
	value, err := number(row[field])
	return value, err == nil
}
