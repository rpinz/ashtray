// Package web provides the Go latency dashboard.
package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/smokeping"
)

//go:embed templates/*.html static/*
var assets embed.FS

var templates = template.Must(template.New("").Funcs(template.FuncMap{
	"viewHead":          ViewHead,
	"graphPaletteIndex": func(index int) int { return index % len(solarizedGraphPalette) },
}).ParseFS(assets, "templates/*.html"))

const ReferrerPolicy = "strict-origin-when-cross-origin"

// WithReferrerPolicy sets the dashboard listener's default referrer policy.
func WithReferrerPolicy(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", ReferrerPolicy)
		next.ServeHTTP(w, r)
	})
}

// Message is the probe message format consumed by the dashboard.
type Message = message.Message

type sample struct {
	ts            float64
	avg, min, max float64
	loss          float64
	hasLatency    bool
	hop           int
	raw           json.RawMessage
	sequence      uint64
	cycle         uint64
}

type targetKey struct {
	source string
	host   string
	metric string
	route  string
}

// Target supplies optional display metadata for a source and host.
type Target struct {
	Source       string
	Host         string
	Name         string
	FriendlyName string
	Color        string
	Groups       []string
	GroupDetails map[string]TargetDisplay
}

// TargetDisplay holds group-specific display metadata.
type TargetDisplay struct {
	Name, Color string
}

// GroupPlot selects the field displayed in a group's combined graph.
type GroupPlot struct {
	Source, Name, Field, Kind string
	GraphName                 string
	LegacyUnsupported         bool
	DisplayName               string
	DisableInspect            bool
	InspectLayout             string
	Presentation              *GraphPresentation
	LegacyIntervals           []int
}

// TargetNode describes one entry in an optional target navigation tree.
type TargetNode struct {
	Label, Source, Group, Title, Remark string
	Hierarchy                           string
	Depth                               int
	Hidden                              bool
	Alternate, HierarchyHeader          bool
	SmokeHistoryHost                    string
	RemoteSmokeHistory                  []RemoteSmokeTarget
}

type TargetHierarchyOption struct {
	Name, Title string
}

type navigationView struct {
	TargetTree                                            []TargetNode
	TargetHierarchies                                     []TargetHierarchyOption
	CurrentHierarchy, CurrentSource, CurrentGroup         string
	CurrentPage, SmokeChartsMenu                          string
	HasSmokeCharts, HasTimingDiagnostics, HasPublicStatus bool
	HasIncidentHistory, HasMaintenance                    bool
	RefreshNavigation                                     bool
}

func (d *Dashboard) navigation(hierarchy, source, group, page string) (navigationView, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	tree, _, hierarchies, valid := d.visibleTargetTreeLocked(hierarchy)
	return navigationView{
		TargetTree: tree, TargetHierarchies: hierarchies, CurrentHierarchy: hierarchy,
		CurrentSource: source, CurrentGroup: group, CurrentPage: page,
		HasSmokeCharts: len(d.smokeCharts) != 0, HasTimingDiagnostics: d.timingDiagnostics,
		HasPublicStatus: d.publicStatus, SmokeChartsMenu: d.smokeChartsMenu,
		HasIncidentHistory: d.incidentHistory, HasMaintenance: d.maintenance,
	}, valid
}

// Dashboard stores a bounded history for each source and host.
type Dashboard struct {
	mu                   sync.RWMutex
	limit                int
	typeLimits           map[string]int
	targets              map[targetKey][]sample
	routes               map[targetKey][]sample
	records              map[targetKey][]sample
	rpcWindows           map[string][]uint64
	metricKeys           map[targetKey]map[string]struct{}
	firstSeen            map[targetKey]uint64
	labels               map[targetKey]Target
	groupFields          map[string]map[string]string
	groupKinds           map[string]map[string]string
	groupInspect         map[string]map[string]GroupPlot
	legacyGraphs         map[string]GroupPlot
	history              HistoryFetcher
	historyFields        map[string]map[string]bool
	smokeHistory         SmokeHistoryFetcher
	smokeDetailHistory   SmokeHistoryFetcher
	smokePlotHistory     SmokeOverviewHistoryFetcher
	smokeOverviewHistory SmokeOverviewHistoryFetcher
	smokeSources         map[string]bool
	smokeHosts           map[string]string
	smokeRanges          []SmokeHistoryRange
	smokeWidth           int
	smokeHeight          int
	detailMaxRTT         float64
	detailLogarithmic    bool
	unisonTolerance      float64
	overviewRange        string
	overviewMaxRTT       float64
	overviewMedianColor  string
	smokeGraphColors     smokeGraphColors
	multihostColors      []string
	overviewTimeFormat   string
	detailTimeFormat     string
	detailNoDataColor    string
	detailLossBackground bool
	detailLossColors     []smokeping.DetailLossColor
	detailUptimeColors   []smokeping.DetailUptimeColor
	overviewWidth        int
	overviewHeight       int
	remoteSmoke          map[targetKey]RemoteSmokeTarget
	remoteLinks          map[targetKey][]RemoteSmokeTarget
	remoteTreeLinks      map[string][]RemoteSmokeTarget
	smokeComparisons     map[targetKey]SmokeComparisonTarget
	smokeDualStack       map[targetKey]SmokeDualStackComparison
	smokeCharts          []SmokeChart
	smokeChartHistory    map[targetKey]sample
	smokeChartsMenu      string
	smokeChartsTitle     string
	targetTree           []TargetNode
	literalSearch        bool
	timingDiagnostics    bool
	publicStatus         bool
	statusSummary        func() PublicStatusPage
	incidentHistory      bool
	maintenance          bool
	layout               *Layout
	sequence             uint64
}

// ConfigureTimingDiagnostics controls the link to the opt-in diagnostic.
func (d *Dashboard) ConfigureTimingDiagnostics(enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.timingDiagnostics = enabled
}

// ConfigurePublicStatus controls the private dashboard's public status link.
func (d *Dashboard) ConfigurePublicStatus(enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.publicStatus = enabled
}

// ConfigureStatusSummary supplies the configured public detector's current state.
func (d *Dashboard) ConfigureStatusSummary(snapshot func() PublicStatusPage) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.statusSummary = snapshot
}

// ConfigureOperationalPages controls links to the independently protected pages.
func (d *Dashboard) ConfigureOperationalPages(incidentHistory, maintenance bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.incidentHistory = incidentHistory
	d.maintenance = maintenance
}

// ConfigureTargetTree sets the optional native target navigation tree.
func (d *Dashboard) ConfigureTargetTree(nodes []TargetNode) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.targetTree = append([]TargetNode(nil), nodes...)
}

// ConfigureTargetSearch selects literal matching instead of regular expressions.
func (d *Dashboard) ConfigureTargetSearch(literal bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.literalSearch = literal
}

// ConfigureTypeLimits overrides the default history limit for individual data types.
func (d *Dashboard) ConfigureTypeLimits(limits map[string]int) error {
	copy := make(map[string]int, len(limits))
	for kind, limit := range limits {
		if limit <= 0 {
			return fmt.Errorf("history limit for %q must be positive", kind)
		}
		copy[kind] = limit
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.typeLimits = copy
	return nil
}

func (d *Dashboard) historyLimit(kind string) int {
	if limit := d.typeLimits[kind]; limit > 0 {
		return limit
	}
	return d.limit
}

func appendSample(history []sample, value sample, limit int) ([]sample, uint64) {
	if len(history) > 0 && history[len(history)-1].cycle == value.cycle {
		value.sequence = history[len(history)-1].sequence
		history[len(history)-1] = value
	} else {
		history = append(history, value)
		if len(history) > limit {
			history = append([]sample(nil), history[len(history)-limit:]...)
		}
	}
	return history, value.sequence
}

// ConfigureGroupPlots sets the plotted field for configured groups.
func (d *Dashboard) ConfigureGroupPlots(plots []GroupPlot) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.groupFields = make(map[string]map[string]string)
	d.groupKinds = make(map[string]map[string]string)
	d.groupInspect = make(map[string]map[string]GroupPlot)
	for _, plot := range plots {
		plot.Presentation = cloneGraphPresentation(plot.Presentation)
		plot.LegacyIntervals = append([]int(nil), plot.LegacyIntervals...)
		if d.groupFields[plot.Source] == nil {
			d.groupFields[plot.Source] = make(map[string]string)
			d.groupKinds[plot.Source] = make(map[string]string)
			d.groupInspect[plot.Source] = make(map[string]GroupPlot)
		}
		d.groupFields[plot.Source][plot.Name] = plot.Field
		d.groupKinds[plot.Source][plot.Name] = plot.Kind
		d.groupInspect[plot.Source][plot.Name] = plot
	}
}

// ConfigureLegacyGraphs sets the supported named graph definitions.
func (d *Dashboard) ConfigureLegacyGraphs(graphs map[string]GroupPlot) {
	copy := make(map[string]GroupPlot, len(graphs))
	for name, plot := range graphs {
		plot.Presentation = cloneGraphPresentation(plot.Presentation)
		plot.LegacyIntervals = append([]int(nil), plot.LegacyIntervals...)
		copy[name] = plot
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.legacyGraphs = copy
}

// Layout describes the supported subset of a graphsrv dashboard layout.
type Layout struct {
	IndexColumns int
	IndexRows    int
	IndexTitle   string
	IndexRemark  string
	Title        string
	Rows         []LayoutRow
	Named        map[string][]LayoutRow
	NamedTitles  map[string]string
}

type LayoutRow struct {
	Height  float64
	Columns []LayoutColumn
}

type LayoutColumn struct {
	Width           int
	Kind            string
	Name            string
	Field           string
	Presentation    *GraphPresentation
	RefreshInterval int
	DefaultGraph    string
}

func cloneLayoutColumns(columns []LayoutColumn) []LayoutColumn {
	result := append([]LayoutColumn(nil), columns...)
	for i := range result {
		result[i].Presentation = cloneGraphPresentation(result[i].Presentation)
	}
	return result
}

// ConfigureLayout sets the group detail layout before serving requests.
func (d *Dashboard) ConfigureLayout(layout *Layout) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if layout == nil {
		layout = defaultLayout()
	}
	copy := *layout
	copy.Rows = make([]LayoutRow, len(layout.Rows))
	for i, row := range layout.Rows {
		copy.Rows[i] = row
		copy.Rows[i].Columns = cloneLayoutColumns(row.Columns)
	}
	copy.Named = make(map[string][]LayoutRow, len(layout.Named))
	copy.NamedTitles = make(map[string]string, len(layout.NamedTitles))
	for name, title := range layout.NamedTitles {
		copy.NamedTitles[name] = title
	}
	for name, rows := range layout.Named {
		copy.Named[name] = make([]LayoutRow, len(rows))
		for i, row := range rows {
			copy.Named[name][i] = row
			copy.Named[name][i].Columns = cloneLayoutColumns(row.Columns)
		}
	}
	d.layout = &copy
}

// NewDashboard constructs a dashboard with a per-target history limit.
func NewDashboard(limit int) (*Dashboard, error) {
	if limit <= 0 {
		return nil, errors.New("history limit must be positive")
	}
	return &Dashboard{limit: limit, targets: make(map[targetKey][]sample), routes: make(map[targetKey][]sample), records: make(map[targetKey][]sample), rpcWindows: make(map[string][]uint64), metricKeys: make(map[targetKey]map[string]struct{}), firstSeen: make(map[targetKey]uint64), labels: make(map[targetKey]Target), layout: defaultLayout()}, nil
}

// ConfigureTargets sets display metadata independently of probe histories.
func (d *Dashboard) ConfigureTargets(targets []Target) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, target := range targets {
		key := targetKey{source: target.Source, host: target.Host}
		target.Groups = append([]string(nil), target.Groups...)
		if target.GroupDetails != nil {
			details := make(map[string]TargetDisplay, len(target.GroupDetails))
			for group, display := range target.GroupDetails {
				details[group] = display
			}
			target.GroupDetails = details
		}
		d.labels[key] = target
	}
}

func parseDashboardPing(row map[string]any, timestamp float64, hop int) (string, sample, error) {
	host, ok := row["host"].(string)
	if !ok || host == "" {
		return "", sample{}, errors.New("missing host")
	}
	loss, err := number(row["loss"])
	if err != nil || loss < 0 || loss > 1 {
		return "", sample{}, errors.New("loss must be between 0 and 1")
	}
	s := sample{ts: timestamp, loss: loss, hop: hop}
	if _, ok := row["avg"]; ok {
		s.avg, err = number(row["avg"])
		if err != nil {
			return "", sample{}, errors.New("invalid average latency")
		}
		s.min, err = number(row["min"])
		if err != nil {
			return "", sample{}, errors.New("invalid minimum latency")
		}
		s.max, err = number(row["max"])
		tolerance := 1e-9 * math.Max(1, math.Max(math.Abs(s.min), math.Max(math.Abs(s.avg), math.Abs(s.max))))
		if err != nil || s.min < -tolerance || s.min > s.avg+tolerance || s.avg > s.max+tolerance {
			return "", sample{}, fmt.Errorf("invalid latency range: min=%v avg=%v max=%v", s.min, s.avg, s.max)
		}
		s.hasLatency = true
	} else if loss != 1 {
		return "", sample{}, errors.New("missing latency for incomplete packet loss")
	}
	s.raw, err = json.Marshal(row)
	if err != nil {
		return "", sample{}, fmt.Errorf("encode ping data: %w", err)
	}
	return host, s, nil
}

// Emit stores probe results. A malformed message is rejected without storing it.
func (d *Dashboard) Emit(msg Message) error {
	if msg.Type != "fping" && msg.Type != "fping_mtr" && msg.Type != "logparse" && msg.Type != "command" {
		return fmt.Errorf("unsupported dashboard message type %q", msg.Type)
	}
	if msg.Source == "" || math.IsNaN(msg.TS) || math.IsInf(msg.TS, 0) {
		return errors.New("message must have a source and finite timestamp")
	}

	type update struct {
		key      targetKey
		sample   sample
		rowIndex int
	}
	var updates []update
	var routes []update
	var records []update
	type input struct {
		row      map[string]any
		route    string
		hop      int
		rowIndex int
	}
	var rows []input
	for i, row := range msg.Data {
		if msg.Type != "fping_mtr" {
			rows = append(rows, input{row: row, rowIndex: i})
			continue
		}
		target, ok := row["host"].(string)
		if !ok || target == "" {
			return fmt.Errorf("row %d: missing MTR target", i)
		}
		hops, ok := row["data"].(map[string]any)
		if !ok {
			return fmt.Errorf("row %d: invalid MTR hop data", i)
		}
		var order []string
		switch list := row["hops"].(type) {
		case []string:
			order = list
		case []any:
			for _, value := range list {
				host, valid := value.(string)
				if !valid {
					return fmt.Errorf("row %d: invalid MTR hop", i)
				}
				order = append(order, host)
			}
		default:
			return fmt.Errorf("row %d: invalid MTR hop list", i)
		}
		seen := make(map[string]bool)
		for index, host := range order {
			if host == "" || seen[host] {
				return fmt.Errorf("row %d: invalid or duplicate MTR hop", i)
			}
			seen[host] = true
			value, exists := hops[host]
			if !exists {
				continue
			}
			hop, ok := value.(map[string]any)
			hopHost, valid := hop["host"].(string)
			if !ok || !valid || hopHost != host {
				return fmt.Errorf("row %d: invalid MTR result for %q", i, host)
			}
			rows = append(rows, input{row: hop, route: target, hop: index, rowIndex: i})
		}
		for host := range hops {
			if !seen[host] {
				return fmt.Errorf("row %d: MTR data contains unknown hop %q", i, host)
			}
		}
		raw, err := json.Marshal(row)
		if err != nil {
			return fmt.Errorf("row %d: encode MTR data: %w", i, err)
		}
		routes = append(routes, update{key: targetKey{source: msg.Source, host: target}, sample: sample{ts: msg.TS, raw: raw}, rowIndex: i})
	}
	for _, item := range rows {
		i := item.rowIndex
		row := item.row
		// fping emits null for lines it could not parse.
		if row == nil {
			if msg.Type == "command" {
				return fmt.Errorf("row %d: command result must be a mapping", i)
			}
			continue
		}
		if msg.Type == "logparse" {
			path, ok := row["path"].(string)
			if !ok || path == "" {
				return fmt.Errorf("row %d: missing log path", i)
			}
			raw, err := json.Marshal(row)
			if err != nil {
				return fmt.Errorf("row %d: encode log data: %w", i, err)
			}
			records = append(records, update{key: targetKey{source: msg.Source, host: path}, sample: sample{ts: msg.TS, raw: raw}, rowIndex: i})
			for key, value := range row {
				if key == "ts" || key == "path" || value == nil {
					continue
				}
				n, err := message.NumberOrBool(value)
				if errors.Is(err, message.ErrNotNumeric) {
					continue
				}
				if err != nil {
					return fmt.Errorf("row %d: invalid numeric field %q", i, key)
				}
				updates = append(updates, update{key: targetKey{source: msg.Source, host: path, metric: key}, sample: sample{ts: msg.TS, min: n, max: n, avg: n, hasLatency: true, raw: raw}, rowIndex: i})
			}
			continue
		}
		host, s, err := parseDashboardPing(row, msg.TS, item.hop)
		if err != nil {
			return fmt.Errorf("row %d: %w", i, err)
		}
		updates = append(updates, update{key: targetKey{source: msg.Source, host: host, route: item.route}, sample: s, rowIndex: i})
	}

	if msg.Type == "logparse" || msg.Type == "fping_mtr" {
		last := make(map[targetKey]int)
		input := records
		if msg.Type == "fping_mtr" {
			input = routes
		}
		for _, update := range input {
			last[update.key] = update.rowIndex
		}
		filtered := updates[:0]
		for _, update := range updates {
			key := targetKey{source: update.key.source, host: update.key.host}
			if msg.Type == "fping_mtr" {
				key.host = update.key.route
			}
			if last[key] == update.rowIndex {
				filtered = append(filtered, update)
			}
		}
		updates = filtered
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	limit := d.historyLimit(msg.Type)
	var cycle uint64
	if _, exists := d.rpcWindows[msg.Source]; exists || len(updates)+len(routes)+len(records) > 0 {
		d.sequence++
		cycle = d.sequence
		window := append(d.rpcWindows[msg.Source], d.sequence)
		if len(window) > limit {
			window = append([]uint64(nil), window[len(window)-limit:]...)
		}
		d.rpcWindows[msg.Source] = window
	}
	routeSequences := make(map[int]uint64, len(routes))
	affectedRoutes := make(map[targetKey]struct{}, len(routes))
	for _, update := range routes {
		d.sequence++
		update.sample.sequence = d.sequence
		update.sample.cycle = cycle
		affectedRoutes[update.key] = struct{}{}
		history, sequence := appendSample(d.routes[update.key], update.sample, limit)
		routeSequences[update.rowIndex] = sequence
		d.routes[update.key] = history
	}
	recordSequences := make(map[int]uint64, len(records))
	affected := make(map[targetKey]struct{})
	for _, update := range records {
		d.sequence++
		update.sample.sequence = d.sequence
		update.sample.cycle = cycle
		history, sequence := appendSample(d.records[update.key], update.sample, limit)
		recordSequences[update.rowIndex] = sequence
		if _, exists := d.firstSeen[update.key]; !exists {
			d.firstSeen[update.key] = sequence
		}
		affected[update.key] = struct{}{}
		d.records[update.key] = history
	}
	previousRow := -1
	for _, update := range updates {
		if msg.Type == "logparse" {
			update.sample.sequence = recordSequences[update.rowIndex]
			key := targetKey{source: update.key.source, host: update.key.host}
			if d.metricKeys[key] == nil {
				d.metricKeys[key] = make(map[string]struct{})
			}
			d.metricKeys[key][update.key.metric] = struct{}{}
		} else if msg.Type != "fping_mtr" && update.rowIndex != previousRow {
			d.sequence++
			previousRow = update.rowIndex
		}
		if msg.Type == "fping_mtr" {
			update.sample.sequence = routeSequences[update.rowIndex]
		} else if msg.Type != "logparse" {
			update.sample.sequence = d.sequence
		}
		update.sample.cycle = cycle
		displayKey := targetKey{source: update.key.source, host: update.key.host, route: update.key.route}
		if _, exists := d.firstSeen[displayKey]; !exists {
			d.firstSeen[displayKey] = update.sample.sequence
		}
		history, _ := appendSample(d.targets[update.key], update.sample, limit)
		d.targets[update.key] = history
	}
	if len(affectedRoutes) > 0 {
		for key, history := range d.targets {
			if key.route == "" {
				continue
			}
			routeKey := targetKey{source: key.source, host: key.route}
			if _, exists := affectedRoutes[routeKey]; !exists {
				continue
			}
			earliest := d.routes[routeKey][0].sequence
			i := 0
			for i < len(history) && history[i].sequence < earliest {
				i++
			}
			if i == len(history) {
				delete(d.targets, key)
				delete(d.firstSeen, key)
			} else if i > 0 {
				d.targets[key] = append([]sample(nil), history[i:]...)
			}
		}
	}
	for key := range affected {
		earliest := d.records[key][0].sequence
		for metric := range d.metricKeys[key] {
			metricKey := targetKey{source: key.source, host: key.host, metric: metric}
			history := d.targets[metricKey]
			i := 0
			for i < len(history) && history[i].sequence < earliest {
				i++
			}
			if i == len(history) {
				delete(d.targets, metricKey)
				delete(d.metricKeys[key], metric)
			} else if i > 0 {
				d.targets[metricKey] = append([]sample(nil), history[i:]...)
			}
		}
		if len(d.metricKeys[key]) == 0 {
			delete(d.metricKeys, key)
		}
	}
	return nil
}

func number(value any) (float64, error) {
	return message.Number(value)
}

type whisker struct {
	X, MinY, MaxY, AvgY string
}

type card struct {
	Source, Host, Metric, Updated, Latency, Loss string
	Name, FriendlyName, Sender, Color            string
	Groups                                       []string
	RawHost                                      string
	HistoryFields                                []string
	SmokeHistory                                 bool
	RemoteSmokeHistory                           []RemoteSmokeTarget
	Lines                                        []string
	Whiskers                                     []whisker
	Smoke                                        []smokeColumn
	SmokeSummary                                 smokeHistorySummary
	SmokeTicks                                   []smokeTimeTick
	Axes                                         graphAxes
	axisMin, axisMax                             float64
	axisHasValues                                bool
	keyMetric                                    string
	firstSequence                                uint64
}

func (d *Dashboard) cards() []card {
	return d.cardsForField("")
}

func (d *Dashboard) cardsForField(field string) []card {
	return d.cardsForFieldAndSmoke(field, false)
}

func (d *Dashboard) cardsForFieldAndSmoke(field string, smoke bool) []card {
	d.mu.RLock()
	defer d.mu.RUnlock()
	keys := make([]targetKey, 0, len(d.targets))
	for key := range d.targets {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].source == keys[j].source {
			if keys[i].route != keys[j].route {
				return keys[i].route < keys[j].route
			}
			if keys[i].route != "" {
				left, right := d.targets[keys[i]], d.targets[keys[j]]
				if left[len(left)-1].hop != right[len(right)-1].hop {
					return left[len(left)-1].hop < right[len(right)-1].hop
				}
			}
			if keys[i].host == keys[j].host {
				return keys[i].metric < keys[j].metric
			}
			return keys[i].host < keys[j].host
		}
		return keys[i].source < keys[j].source
	})
	cards := make([]card, 0, len(keys))
	for _, key := range keys {
		history := d.targets[key]
		last := history[len(history)-1]
		c := card{
			Source:        key.source,
			Host:          key.host,
			Metric:        key.metric,
			Updated:       time.Unix(int64(last.ts), 0).UTC().Format(time.RFC3339),
			Latency:       "No response",
			Loss:          fmt.Sprintf("%.1f%%", last.loss*100),
			keyMetric:     key.metric,
			firstSequence: d.firstSeen[targetKey{source: key.source, host: key.host, route: key.route}],
		}
		if field != "" && field != "avg" && key.metric == "" {
			history = append([]sample(nil), history...)
			for i, point := range history {
				value, ok := groupValue(point, "", field)
				history[i].avg, history[i].min, history[i].max, history[i].hasLatency = value, value, value, ok
			}
			last = history[len(history)-1]
			c.Metric = field
			c.Latency = "No data"
		}
		if key.route != "" {
			c.Host = fmt.Sprintf("%s / hop %d: %s", key.route, last.hop+1, key.host)
		}
		if key.route == "" {
			if key.metric == "" && d.smokeSources[key.source] {
				c.SmokeHistory, c.RawHost = true, key.host
			}
			if key.metric == "" {
				c.RemoteSmokeHistory = d.remoteLinks[targetKey{source: key.source, host: key.host}]
			}
			for field, enabled := range d.historyFields[key.source] {
				if enabled && ((key.metric != "" && key.metric == field) || (key.metric == "" && pingHistoryField(field))) {
					c.HistoryFields = append(c.HistoryFields, field)
				}
			}
			sort.Strings(c.HistoryFields)
			if len(c.HistoryFields) > 0 {
				c.RawHost = key.host
			}
		}
		metadataHost := key.host
		if key.route != "" {
			metadataHost = key.route
		}
		meta := d.labels[targetKey{source: key.source, host: metadataHost}]
		if key.route == "" && meta.Name != "" && meta.Name != key.host {
			c.Name = meta.Name
		}
		if key.route == "" {
			c.FriendlyName = meta.FriendlyName
		}
		if remote, ok := d.remoteSmoke[targetKey{source: key.source, host: key.host}]; ok {
			c.Sender = remote.Sender
		}
		c.Color, c.Groups = meta.Color, meta.Groups
		if last.hasLatency {
			c.Latency = fmt.Sprintf("%.2f ms", last.avg)
			if c.Metric != "" {
				c.Latency = strconv.FormatFloat(last.avg, 'f', -1, 64)
			}
		}
		plotHistory := append([]sample(nil), history...)
		sort.SliceStable(plotHistory, func(i, j int) bool { return plotHistory[i].ts < plotHistory[j].ts })
		c.Lines, c.Whiskers = chartSamples(plotHistory, true)
		minimum, maximum, hasValues := graphSampleBounds(plotHistory)
		c.axisMin, c.axisMax, c.axisHasValues = minimum, maximum, hasValues
		axisField := field
		if key.metric != "" {
			axisField = key.metric
		}
		c.Axes.Label = graphValueLabel(axisField, key.metric != "")
		c.Axes.Values = graphValueTicks(minimum, maximum, "", hasValues)
		c.Axes.Times, c.Axes.TimeNotice = graphTimeTicks(plotHistory[0].ts, plotHistory[len(plotHistory)-1].ts, true)
		if smoke && key.metric == "" {
			smokeHistory := append([]sample(nil), history...)
			sort.SliceStable(smokeHistory, func(i, j int) bool { return smokeHistory[i].ts < smokeHistory[j].ts })
			c.Smoke = smokeChart(smokeHistory)
			if len(c.Smoke) != 0 {
				maximum := 0.0
				for _, point := range smokeHistory {
					maximum = math.Max(maximum, point.max)
				}
				if maximum == 0 {
					maximum = 1
				}
				c.SmokeSummary.setScale(maximum)
				proportional := len(c.Smoke) == len(smokeHistory)
				if proportional {
					first, last := smokeHistory[0].ts, smokeHistory[len(smokeHistory)-1].ts
					for i := range c.Smoke {
						x := 0.0
						if last > first {
							x = fraction(smokeHistory[i].ts, first, last) * 300
						}
						c.Smoke[i].X = strconv.FormatFloat(x, 'f', 2, 64)
						c.Smoke[i].LossX = strconv.FormatFloat(math.Max(0, math.Min(298, x-1)), 'f', 2, 64)
					}
				}
				c.SmokeTicks = smokeSampleTicks(smokeHistory, proportional)
			}
		}
		cards = append(cards, c)
	}
	return cards
}

func chart(history []sample) ([]string, []whisker) {
	return chartSamples(history, false)
}

func chartSamples(history []sample, byTime bool) ([]string, []whisker) {
	var lines []string
	var whiskers []whisker
	minLatency, maxLatency, _ := graphSampleBounds(history)
	var points []string
	for i, s := range history {
		if !s.hasLatency {
			if len(points) > 0 {
				lines = append(lines, strings.Join(points, " "))
				points = nil
			}
			continue
		}
		x := 0.0
		if len(history) > 1 {
			if byTime {
				first, last := history[0].ts, history[len(history)-1].ts
				if last > first {
					x = fraction(s.ts, first, last) * 300
				}
			} else {
				x = float64(i) * 300 / float64(len(history)-1)
			}
		}
		format := func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }
		y := func(v float64) string { return format(95 - fraction(v, minLatency, maxLatency)*90) }
		points = append(points, format(x)+","+y(s.avg))
		whiskers = append(whiskers, whisker{X: format(x), MinY: y(s.min), MaxY: y(s.max), AvgY: y(s.avg)})
	}
	if len(points) > 0 {
		lines = append(lines, strings.Join(points, " "))
	}
	return lines, whiskers
}

func fraction(value, min, max float64) float64 {
	span := max - min
	if math.IsInf(span, 0) {
		return (value/2 - min/2) / (max/2 - min/2)
	}
	return (value - min) / span
}

// Favicon serves the public-safe dashboard icon.
func Favicon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	icon, err := assets.ReadFile("static/favicon.svg")
	if err != nil {
		http.Error(w, "favicon unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "favicon.svg", time.Time{}, bytes.NewReader(icon))
}

// Handler serves the dashboard and its HTMX refresh endpoint.
func (d *Dashboard) Handler() http.Handler {
	mux := http.NewServeMux()
	static, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err)
	}
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(static))))
	mux.HandleFunc("/ui/", ViewAssets)
	mux.HandleFunc("/favicon.ico", Favicon)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		if source := r.URL.Query().Get("source"); source != "" {
			d.renderLegacyGroup(w, r, source)
			return
		}
		if layout := r.URL.Query().Get("layout"); layout != "" && layout != "index" {
			http.NotFound(w, r)
			return
		}
		d.render(w, r, "index.html")
	})
	mux.HandleFunc("/fragments/targets", func(w http.ResponseWriter, r *http.Request) {
		d.render(w, r, "targets.html")
	})
	mux.HandleFunc("/fragments/navigation", d.renderNavigation)
	mux.HandleFunc("/fragments/status-summary", d.renderStatusSummary)
	mux.HandleFunc("/live", func(w http.ResponseWriter, r *http.Request) {
		d.renderLive(w, r, "live.html")
	})
	mux.HandleFunc("/fragments/live", func(w http.ResponseWriter, r *http.Request) {
		d.renderLive(w, r, "live-content.html")
	})
	mux.HandleFunc("/target-search", d.renderTargetSearch)
	mux.HandleFunc("/history", d.renderHistory)
	mux.HandleFunc("/smoke-history", d.renderSmokeHistory)
	mux.HandleFunc("/smoke-multihost", d.renderSmokeMultihost)
	mux.HandleFunc("/smoke-dualstack", d.renderSmokeDualStack)
	mux.HandleFunc("/smoke-charts", d.renderSmokeCharts)
	mux.HandleFunc("/fragments/smoke-overview", d.renderSmokeOverview)
	mux.HandleFunc("/targets", d.renderTargetsRPC)
	mux.HandleFunc("/graph_data", d.renderGraphDataRPC)
	mux.HandleFunc("/graph", d.renderLegacyGraphScript)
	mux.HandleFunc("/legacy-graph-view", d.renderLegacyGraphFragment)
	mux.HandleFunc("/overview_read_file", renderOverviewReadFile)
	mux.HandleFunc("/view/", func(w http.ResponseWriter, r *http.Request) {
		path, ok := strings.CutPrefix(r.URL.Path, "/view/")
		name, source, found := strings.Cut(path, "/")
		if !ok || !found || name == "" || source == "" {
			http.NotFound(w, r)
			return
		}
		request := r.Clone(r.Context())
		query := request.URL.Query()
		query.Set("layout", name)
		request.URL.RawQuery = query.Encode()
		d.renderLegacyGroup(w, request, source)
	})
	mux.HandleFunc("/group", func(w http.ResponseWriter, r *http.Request) {
		d.renderGroup(w, r, "group.html")
	})
	mux.HandleFunc("/fragments/group", func(w http.ResponseWriter, r *http.Request) {
		d.renderGroup(w, r, "group-content.html")
	})
	return WithReferrerPolicy(mux)
}

func (d *Dashboard) renderNavigation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	hierarchy := r.URL.Query().Get("hierarchy")
	page := r.URL.Query().Get("page")
	if page != "" && page != "overview" && page != "live" {
		http.Error(w, "unknown navigation page", http.StatusBadRequest)
		return
	}
	if page == "" {
		page = "overview"
	}
	view, valid := d.navigation(hierarchy, "", "", page)
	view.RefreshNavigation = true
	if !valid {
		http.Error(w, "unknown target hierarchy", http.StatusBadRequest)
		return
	}
	var body bytes.Buffer
	if err := templates.ExecuteTemplate(&body, "target-tree.html", view); err != nil {
		http.Error(w, "failed to render navigation", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
}

// visibleTargetTreeLocked snapshots the display tree and identifies hidden sources.
// The caller holds d.mu for reading.
func (d *Dashboard) visibleTargetTreeLocked(hierarchy string) ([]TargetNode, map[string]bool, []TargetHierarchyOption, bool) {
	var tree []TargetNode
	var options []TargetHierarchyOption
	hidden := make(map[string]bool)
	primary := make(map[string]bool)
	visible := make(map[string]bool)
	valid := hierarchy == ""
	for _, node := range d.targetTree {
		if node.HierarchyHeader {
			options = append(options, TargetHierarchyOption{Name: node.Hierarchy, Title: node.Label})
			if node.Hierarchy == hierarchy {
				valid = true
			}
			continue
		}
		if !node.Alternate && node.Source != "" {
			primary[node.Source] = true
			for _, remote := range d.remoteTreeLinks[node.Source] {
				primary[remote.Source] = true
			}
		}
		if node.Hidden {
			if node.Source != "" && !node.Alternate {
				hidden[node.Source] = true
				for _, remote := range d.remoteTreeLinks[node.Source] {
					hidden[remote.Source] = true
				}
			}
			continue
		}
		if node.Hierarchy != hierarchy {
			continue
		}
		if node.Source != "" {
			visible[node.Source] = true
			for _, remote := range d.remoteTreeLinks[node.Source] {
				visible[remote.Source] = true
			}
		}
		if d.smokeSources[node.Source] {
			node.SmokeHistoryHost = d.smokeHosts[node.Source]
		}
		node.RemoteSmokeHistory = append([]RemoteSmokeTarget(nil), d.remoteTreeLinks[node.Source]...)
		for i := range node.RemoteSmokeHistory {
			remote := &node.RemoteSmokeHistory[i]
			if remote.Freshness != nil {
				remote.FreshnessStatus = remote.Freshness.Status(time.Now())
			}
			history := d.targets[targetKey{source: remote.Source, host: remote.Host}]
			if len(history) > 0 {
				remote.LatestSample = time.Unix(int64(history[len(history)-1].ts), 0).UTC().Format(time.RFC3339)
			}
		}
		tree = append(tree, node)
	}
	if hierarchy != "" {
		for source := range primary {
			hidden[source] = !visible[source]
		}
	}
	return tree, hidden, options, valid
}

func (d *Dashboard) render(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body bytes.Buffer
	textCards, err := d.textCards()
	if err != nil {
		logging.Printf("vodka", "ERROR", "render dashboard: %v", err)
		http.Error(w, "failed to render dashboard", http.StatusInternalServerError)
		return
	}
	d.mu.RLock()
	layout := d.layout
	hierarchy := r.URL.Query().Get("hierarchy")
	tree, hidden, hierarchies, validHierarchy := d.visibleTargetTreeLocked(hierarchy)
	hasSmokeCharts := len(d.smokeCharts) != 0
	hasTimingDiagnostics := d.timingDiagnostics
	hasPublicStatus := d.publicStatus
	statusSnapshot := d.statusSummary
	hasIncidentHistory := d.incidentHistory
	hasMaintenance := d.maintenance
	smokeChartsMenu := d.smokeChartsMenu
	d.mu.RUnlock()
	if !validHierarchy {
		http.Error(w, "unknown target hierarchy", http.StatusBadRequest)
		return
	}
	visibleTextCards := textCards[:0]
	for _, card := range textCards {
		if !hidden[card.Source] {
			visibleTextCards = append(visibleTextCards, card)
		}
	}
	textCards = visibleTextCards
	page := 1
	if text := r.URL.Query().Get("page"); text != "" {
		var err error
		page, err = strconv.Atoi(text)
		if err != nil || page < 1 {
			http.Error(w, "invalid page", http.StatusBadRequest)
			return
		}
	}
	groups := d.overviewGroups()
	visibleGroups := groups[:0]
	d.mu.RLock()
	for _, group := range groups {
		if hidden[group.Source] {
			continue
		}
		if group.Kind == "dualstack" {
			comparison, exists := d.smokeDualStack[targetKey{source: group.Source, host: group.Name}]
			if !exists || hidden[comparison.IPv4.Source] || hidden[comparison.IPv6.Source] {
				continue
			}
		}
		visibleGroups = append(visibleGroups, group)
	}
	d.mu.RUnlock()
	groups = visibleGroups
	totalPages := 1
	if layout != nil && layout.IndexColumns > 0 && layout.IndexRows > 0 {
		if layout.IndexColumns > int(^uint(0)>>1)/layout.IndexRows {
			http.Error(w, "invalid index grid", http.StatusInternalServerError)
			return
		}
		size := layout.IndexColumns * layout.IndexRows
		if len(groups) > 0 {
			totalPages = (len(groups)-1)/size + 1
		}
		if page > totalPages {
			page = totalPages
		}
		start := (page - 1) * size
		end := len(groups)
		if size < end-start {
			end = start + size
		}
		groups = groups[start:end]
	} else {
		page = 1
	}
	d.mu.RLock()
	for i := range groups {
		group := &groups[i]
		group.Hierarchy = hierarchy
		if group.HistoryHost != "" || group.Kind == "comparison" || group.Kind == "dualstack" {
			continue
		}
		intervals := d.groupInspect[group.Source][group.Name].LegacyIntervals
		if len(intervals) == 0 {
			continue
		}
		interval, err := legacyGraphInterval("", intervals)
		if err != nil {
			d.mu.RUnlock()
			http.Error(w, "invalid configured graph interval", http.StatusInternalServerError)
			return
		}
		key := fmt.Sprintf("%d:%s%d:%s:%d", len(group.Source), group.Source, len(group.Name), group.Name, interval)
		hash := sha256.Sum256([]byte(key))
		group.RefreshID = fmt.Sprintf("index-graph-%x", hash[:8])
		group.Refresh = strconv.Itoa(interval) + "ms"
	}
	d.mu.RUnlock()
	hasLiveSamples := false
	if len(groups) == 0 && len(textCards) == 0 {
		for _, c := range d.cards() {
			if !hidden[c.Source] {
				hasLiveSamples = true
				break
			}
		}
	}
	data := struct {
		Title                string
		Remark               string
		CurrentSource        string
		CurrentGroup         string
		CurrentPage          string
		RefreshNavigation    bool
		IsFragment           bool
		TextCards            []textCard
		TargetTree           []TargetNode
		TargetHierarchies    []TargetHierarchyOption
		CurrentHierarchy     string
		Groups               []groupChart
		IndexColumns         int
		HasLayout            bool
		HasLiveSamples       bool
		HasSmokeCharts       bool
		HasTimingDiagnostics bool
		HasPublicStatus      bool
		HasIncidentHistory   bool
		HasMaintenance       bool
		SmokeChartsMenu      string
		Page                 int
		PreviousPage         int
		NextPage             int
		StatusSummary        *statusSummaryView
	}{TextCards: textCards, TargetTree: tree, TargetHierarchies: hierarchies, CurrentHierarchy: hierarchy, CurrentPage: "overview", RefreshNavigation: true, Groups: groups, HasLayout: layout != nil, HasLiveSamples: hasLiveSamples, HasSmokeCharts: hasSmokeCharts, HasTimingDiagnostics: hasTimingDiagnostics, HasPublicStatus: hasPublicStatus, HasIncidentHistory: hasIncidentHistory, HasMaintenance: hasMaintenance, SmokeChartsMenu: smokeChartsMenu, Page: page, IsFragment: name == "targets.html"}
	if statusSnapshot != nil && name == "index.html" {
		summary := summarizePublicStatus(statusSnapshot())
		data.StatusSummary = &summary
	}
	if page > 1 {
		data.PreviousPage = page - 1
	}
	if page < totalPages {
		data.NextPage = page + 1
	}
	if layout != nil {
		data.IndexColumns = layout.IndexColumns
		data.Title = layout.IndexTitle
		data.Remark = layout.IndexRemark
	}
	if err := templates.ExecuteTemplate(&body, name, data); err != nil {
		http.Error(w, "failed to render dashboard", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
}
