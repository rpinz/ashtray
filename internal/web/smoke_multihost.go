package web

import (
	"bytes"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

// SmokeComparisonMember identifies an existing local or assigned sender RRD.
type SmokeComparisonMember struct {
	Source, Host, Label string
}

// SmokeComparisonTarget is a presentation-only group, not a probe or RRD.
type SmokeComparisonTarget struct {
	Source, Group, Label string
	Members              []SmokeComparisonMember
}

// ConfigureSmokeComparisons validates and atomically replaces comparison targets.
// Configure local hosts, remote targets and history before calling it.
func (d *Dashboard) ConfigureSmokeComparisons(comparisons []SmokeComparisonTarget) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	result := make(map[targetKey]SmokeComparisonTarget, len(comparisons))
	for _, comparison := range comparisons {
		key := targetKey{source: comparison.Source, host: comparison.Group}
		if comparison.Source == "" || comparison.Group == "" || len(comparison.Members) == 0 || len(comparison.Members) > 32 {
			return fmt.Errorf("invalid smoke comparison %q/%q: require 1 to 32 members", comparison.Source, comparison.Group)
		}
		if _, exists := result[key]; exists {
			return fmt.Errorf("duplicate smoke comparison %q/%q", comparison.Source, comparison.Group)
		}
		if _, exists := d.groupFields[comparison.Source][comparison.Group]; exists {
			return fmt.Errorf("smoke comparison %q/%q conflicts with a group", comparison.Source, comparison.Group)
		}
		seen := make(map[targetKey]bool, len(comparison.Members))
		comparison.Members = append([]SmokeComparisonMember(nil), comparison.Members...)
		for i := range comparison.Members {
			member := &comparison.Members[i]
			memberKey := targetKey{source: member.Source, host: member.Host}
			remote, isRemote := d.remoteSmoke[memberKey]
			local := member.Host != "" && d.smokeHosts[member.Source] == member.Host
			if member.Source == "" || (!local && !(isRemote && remote.History)) || !d.smokeSources[member.Source] || d.smokeHistory == nil {
				return fmt.Errorf("unknown or unavailable smoke comparison member %q/%q", member.Source, member.Host)
			}
			if seen[memberKey] {
				return fmt.Errorf("duplicate smoke comparison member %q/%q", member.Source, member.Host)
			}
			seen[memberKey] = true
			if member.Label == "" {
				member.Label = member.Host
				if isRemote {
					member.Label += " / " + remote.Sender
				}
			}
		}
		if comparison.Label == "" {
			comparison.Label = comparison.Source + " / " + comparison.Group
		}
		result[key] = comparison
	}
	d.smokeComparisons = result
	return nil
}

func (d *Dashboard) renderSmokeComparisonGroup(w http.ResponseWriter, r *http.Request, source, group, name string) bool {
	d.mu.RLock()
	comparison, found := d.smokeComparisons[targetKey{source: source, host: group}]
	hierarchy := r.URL.Query().Get("hierarchy")
	tree, _, hierarchies, validHierarchy := d.visibleTargetTreeLocked(hierarchy)
	hasSmokeCharts, hasTimingDiagnostics, hasPublicStatus, smokeChartsMenu := len(d.smokeCharts) != 0, d.timingDiagnostics, d.publicStatus, d.smokeChartsMenu
	hasIncidentHistory, hasMaintenance := d.incidentHistory, d.maintenance
	d.mu.RUnlock()
	if !found {
		return false
	}
	if !validHierarchy {
		http.Error(w, "unknown target hierarchy", http.StatusBadRequest)
		return true
	}
	if layout := r.URL.Query().Get("layout"); layout != "" && layout != "detail" {
		http.NotFound(w, r)
		return true
	}
	view := struct {
		SmokeComparisonTarget
		TargetTree                                            []TargetNode
		TargetHierarchies                                     []TargetHierarchyOption
		CurrentHierarchy                                      string
		CurrentSource, CurrentGroup                           string
		CurrentPage                                           string
		RefreshNavigation                                     bool
		HasSmokeCharts, HasTimingDiagnostics, HasPublicStatus bool
		HasIncidentHistory, HasMaintenance                    bool
		SmokeChartsMenu                                       string
	}{comparison, tree, hierarchies, hierarchy, source, group, "", false, hasSmokeCharts, hasTimingDiagnostics, hasPublicStatus, hasIncidentHistory, hasMaintenance, smokeChartsMenu}
	templateName := "smoke-multigroup-content.html"
	if name == "group.html" {
		templateName = "smoke-multigroup.html"
	}
	var body bytes.Buffer
	if err := templates.ExecuteTemplate(&body, templateName, view); err != nil {
		http.Error(w, "failed to render comparison", http.StatusInternalServerError)
		return true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
	return true
}

type multihostPoint struct{ X, Y, Description string }
type multihostSeries struct {
	SmokeComparisonMember
	Color, Error       string
	Lines              []string
	Bands              []string
	BandColumns        []smokeColumn
	Points             []multihostPoint
	OverviewStatistics smokeOverviewStatistics
}

type multihostView struct {
	SmokeComparisonTarget
	Nav                              navigationView
	Selected, LinkRange, From, Until string
	Anchor                           int64
	Ranges                           []SmokeHistoryRange
	Series                           []multihostSeries
	Axes                             graphAxes
	Width, Height                    int
	HasData                          bool
	LimitEmpty                       bool
	Overview                         bool
	GraphColors                      smokeGraphColors
}

// ConfigureSmokeMultihostColors sets the cyclic multihost median palette.
func (d *Dashboard) ConfigureSmokeMultihostColors(colors [][3]byte) {
	palette := make([]string, len(colors))
	for i, color := range colors {
		palette[i] = fmt.Sprintf("#%02x%02x%02x", color[0], color[1], color[2])
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.multihostColors = palette
}

func (d *Dashboard) renderSmokeMultihost(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	d.mu.RLock()
	comparison, found := d.smokeComparisons[targetKey{source: r.URL.Query().Get("source"), host: r.URL.Query().Get("group")}]
	fetch := d.smokeHistory
	overviewFetch := d.smokeOverviewHistory
	plotFetch := d.smokePlotHistory
	ranges := append([]SmokeHistoryRange(nil), d.smokeRanges...)
	overviewRange := d.overviewRange
	width, height := d.smokeWidth, d.smokeHeight
	overviewWidth, overviewHeight := d.overviewWidth, d.overviewHeight
	overviewMaxRTT := d.overviewMaxRTT
	palette := append([]string(nil), d.multihostColors...)
	graphColors := d.smokeGraphColors
	d.mu.RUnlock()
	if !found || fetch == nil {
		http.NotFound(w, r)
		return
	}
	if len(ranges) == 0 {
		ranges = []SmokeHistoryRange{{"1h", "1h"}, {"1d", "1d"}, {"7d", "7d"}}
	}
	span := r.URL.Query().Get("range")
	overview := r.URL.Query().Get("overview")
	if overview != "" && overview != "1" {
		http.Error(w, "unsupported comparison view", http.StatusBadRequest)
		return
	}
	if overview == "1" {
		width, height = overviewWidth, overviewHeight
	}
	if span == "" {
		span = ranges[0].Range
		if overview == "1" && overviewRange != "" {
			span = overviewRange
		}
	}
	validRange := false
	for _, option := range ranges {
		validRange = validRange || option.Range == span
	}
	linkRange := span
	if !validRange && overview == "1" && span == overviewRange {
		linkRange = ranges[0].Range
	} else if !validRange {
		http.Error(w, "unsupported history range", http.StatusBadRequest)
		return
	}
	duration, err := smokeping.ParseDetailRange(span)
	if err != nil {
		http.Error(w, "invalid configured history range", http.StatusInternalServerError)
		return
	}
	end := time.Now().Unix()
	if value := r.URL.Query().Get("until"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed <= int64(duration/time.Second) || parsed > end {
			http.Error(w, "invalid history end time", http.StatusBadRequest)
			return
		}
		end = parsed
	}
	view := multihostView{SmokeComparisonTarget: comparison, Selected: span, LinkRange: linkRange, Ranges: ranges, Anchor: end, Width: width, Height: height, Overview: overview == "1", GraphColors: graphColors}
	var validHierarchy bool
	view.Nav, validHierarchy = d.navigation(r.URL.Query().Get("hierarchy"), comparison.Source, comparison.Group, "")
	if !validHierarchy {
		http.Error(w, "unknown target hierarchy", http.StatusBadRequest)
		return
	}
	type dataSeries struct {
		series SmokeHistorySeries
		valid  bool
	}
	data := make([]dataSeries, len(comparison.Members))
	first, last, maximum := math.Inf(1), math.Inf(-1), 0.0
	if len(palette) == 0 {
		palette = solarizedGraphPalette[:]
	}
	for i, member := range comparison.Members {
		display := multihostSeries{SmokeComparisonMember: member, Color: palette[i%len(palette)]}
		var series SmokeHistorySeries
		var err error
		if overview == "1" && overviewFetch != nil && width > 0 {
			series, err = overviewFetch(r.Context(), member.Source, member.Host, "-"+span, end, map[string]any{"host": member.Host}, width)
		} else if overview != "1" && plotFetch != nil && width >= 10 {
			series, err = plotFetch(r.Context(), member.Source, member.Host, "-"+span, end, map[string]any{"host": member.Host}, width)
		} else {
			series, err = fetch(r.Context(), member.Source, member.Host, "-"+span, end, map[string]any{"host": member.Host})
		}
		if r.Context().Err() != nil {
			return
		}
		_, valid := smokeHistoryChart(series.Points)
		_, timestampsValid := smokeTimeTicks(series)
		if err != nil || !valid || !timestampsValid {
			display.Error = "History unavailable."
		} else {
			if overview == "1" {
				display.OverviewStatistics = summarizeOverviewReplies(series.Points, series.GraphStats)
				for _, point := range series.Points {
					if !math.IsNaN(point.Median) && overviewMaxRTT > 0 && point.Median > overviewMaxRTT*1000 {
						view.LimitEmpty = true
					}
				}
				series.Points = limitOverviewPoints(series.Points, overviewMaxRTT)
			}
			data[i] = dataSeries{series, true}
			if len(series.Points) > 0 {
				first = math.Min(first, float64(series.From+series.Step))
				last = math.Max(last, float64(series.From+int64(len(series.Points))*series.Step))
			}
			for _, point := range series.Points {
				if !math.IsNaN(point.Median) {
					view.HasData = true
					upper := point.Median
					if overview == "1" {
						upper += overviewReplyDeviation(point.Pings) / 2
						if math.IsInf(upper, 0) {
							upper = math.MaxFloat64
						}
					}
					maximum = math.Max(maximum, upper)
				}
			}
		}
		view.Series = append(view.Series, display)
	}
	if maximum == 0 {
		maximum = 1
	}
	view.Axes.Label = "Latency (ms)"
	view.Axes.Values = graphValueTicks(0, maximum, "", true)
	view.Axes.Times, view.Axes.TimeNotice = graphTimeTicks(first, last, !math.IsInf(first, 1))
	if !math.IsInf(first, 1) {
		view.From, view.Until = time.Unix(int64(first), 0).UTC().Format(time.RFC3339), time.Unix(int64(last), 0).UTC().Format(time.RFC3339)
	}
	for i, item := range data {
		if !item.valid {
			continue
		}
		var segment []string
		flush := func() {
			if len(segment) > 1 {
				view.Series[i].Lines = append(view.Series[i].Lines, strings.Join(segment, " "))
			}
			segment = nil
		}
		var columns []smokeColumn
		for index, point := range item.series.Points {
			if math.IsNaN(point.Median) {
				flush()
				columns = append(columns, smokeColumn{})
				continue
			}
			stamp := float64(item.series.From + int64(index+1)*item.series.Step)
			x := 0.0
			if last > first {
				x = fraction(stamp, first, last) * 300
			}
			y := 95 - fraction(point.Median, 0, maximum)*90
			p := multihostPoint{
				X: strconv.FormatFloat(x, 'f', 2, 64), Y: strconv.FormatFloat(y, 'f', 2, 64),
				Description: time.Unix(int64(stamp), 0).UTC().Format(time.RFC3339) + " UTC - " + view.Series[i].Label + ": " + formatSmokeValue(point.Median, 2) + " ms",
			}
			view.Series[i].Points = append(view.Series[i].Points, p)
			segment = append(segment, p.X+","+p.Y)
			if overview == "1" {
				half := overviewReplyDeviation(point.Pings) / 2
				upper := point.Median + half
				if math.IsInf(upper, 0) {
					upper = math.MaxFloat64
				}
				bandY := func(value float64) string {
					return strconv.FormatFloat(95-fraction(value, 0, maximum)*90, 'f', 2, 64)
				}
				columns = append(columns, smokeColumn{X: p.X, HasMedian: true, Layers: []smokeLayer{{
					Low: bandY(math.Max(0, point.Median-half)), High: bandY(upper),
				}}})
			}
		}

		flush()
		if overview == "1" {
			view.Series[i].Bands = smokeOverviewBands(columns)
			view.Series[i].BandColumns = columns
		}
	}
	name := "smoke-multihost-page.html"
	w.Header().Add("Vary", "HX-Request")
	if r.Header.Get("HX-Request") == "true" {
		name = "smoke-multihost.html"
	}
	var body bytes.Buffer
	if err := templates.ExecuteTemplate(&body, name, view); err != nil {
		http.Error(w, "failed to render comparison", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
}
