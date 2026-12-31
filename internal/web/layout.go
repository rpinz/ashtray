package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/rpinz/ashtray/internal/logging"
)

func defaultLayout() *Layout {
	return &Layout{IndexColumns: 3, IndexRows: 3, Rows: []LayoutRow{
		{Height: 75, Columns: []LayoutColumn{{Width: 12, Kind: "multitarget", Name: "multitarget-1", DefaultGraph: "multitarget"}}},
		{Height: 25, Columns: []LayoutColumn{
			{Width: 4, Kind: "smokestack", Name: "smokestack-1", DefaultGraph: "smokestack"},
			{Width: 4, Kind: "smokestack", Name: "smokestack-2", DefaultGraph: "smokestack"},
			{Width: 4, Kind: "smokestack", Name: "smokestack-3", DefaultGraph: "smokestack"},
		}},
	}}
}

// DefaultLayout returns the default dashboard layout.
func DefaultLayout() *Layout {
	return defaultLayout()
}

func (d *Dashboard) renderLegacyGroup(w http.ResponseWriter, r *http.Request, source string) {
	parts := strings.Split(source, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		http.NotFound(w, r)
		return
	}
	request := r.Clone(r.Context())
	query := request.URL.Query()
	query.Set("source", parts[0])
	query.Set("group", parts[1])
	request.URL.RawQuery = query.Encode()
	d.renderGroup(w, request, "group.html")
}

type pendingSmokeGroup struct {
	Source, Host, Label string
	History             bool
	Remote              []RemoteSmokeTarget
}

func (d *Dashboard) pendingSmokeGroup(source, group string) *pendingSmokeGroup {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, node := range d.targetTree {
		if node.Source == source && node.Group == group {
			host := d.smokeHosts[source]
			if host == "" {
				return nil
			}
			label := d.groupInspect[source][group].DisplayName
			if label == "" {
				label = node.Label
			}
			remote := append([]RemoteSmokeTarget(nil), d.remoteTreeLinks[source]...)
			for i := range remote {
				remote[i].History = remote[i].History && d.smokeSources[remote[i].Source] && d.smokeHistory != nil
			}
			return &pendingSmokeGroup{
				Source: source, Host: host, Label: label,
				History: d.smokeSources[source] && d.smokeHistory != nil, Remote: remote,
			}
		}
		if group != "targets" {
			continue
		}
		for _, remote := range d.remoteTreeLinks[node.Source] {
			if remote.Source != source || remote.Host == "" {
				continue
			}
			label := d.groupInspect[source][group].DisplayName
			if label == "" {
				label = node.Label + " [" + remote.Sender + "]"
			}
			return &pendingSmokeGroup{
				Source: source, Host: remote.Host, Label: label,
				History: remote.History && d.smokeSources[source] && d.smokeHistory != nil,
			}
		}
	}
	return nil
}

func (d *Dashboard) renderGroup(w http.ResponseWriter, r *http.Request, templateName string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	source, name := r.URL.Query().Get("source"), r.URL.Query().Get("group")
	if d.renderSmokeComparisonGroup(w, r, source, name, templateName) {
		return
	}
	d.mu.RLock()
	layout := d.layout
	hasSmokeCharts := len(d.smokeCharts) != 0
	hasTimingDiagnostics := d.timingDiagnostics
	hasPublicStatus := d.publicStatus
	hasIncidentHistory := d.incidentHistory
	hasMaintenance := d.maintenance
	smokeChartsMenu := d.smokeChartsMenu
	var tree []TargetNode
	var hierarchies []TargetHierarchyOption
	hierarchy := r.URL.Query().Get("hierarchy")
	validHierarchy := true
	if templateName == "group.html" {
		tree, _, hierarchies, validHierarchy = d.visibleTargetTreeLocked(hierarchy)
	}
	d.mu.RUnlock()
	if !validHierarchy {
		http.Error(w, "unknown target hierarchy", http.StatusBadRequest)
		return
	}
	if layout == nil || source == "" || name == "" {
		http.NotFound(w, r)
		return
	}
	layoutName := r.URL.Query().Get("layout")
	layoutRows := layout.Rows
	title := layout.Title
	if layoutName != "" && layoutName != "detail" {
		var ok bool
		layoutRows, ok = layout.Named[layoutName]
		if !ok {
			http.NotFound(w, r)
			return
		}
		title = layout.NamedTitles[layoutName]
	}
	var selected groupChart
	found := false
	for _, group := range d.groupCharts() {
		if group.Source == source && group.Name == name {
			selected, found = group, true
			break
		}
	}
	var pending *pendingSmokeGroup
	if !found {
		pending = d.pendingSmokeGroup(source, name)
		if pending == nil {
			http.NotFound(w, r)
			return
		}
		selected.DisplayName = pending.Label
	}
	if title == "" {
		title = selected.DisplayName
		if title == "" {
			title = source + " / " + name
		}
	}
	textCards, err := d.textCards()
	if err != nil {
		logging.Printf("vodka", "ERROR", "render group: %v", err)
		http.Error(w, "failed to render group", http.StatusInternalServerError)
		return
	}
	var selectedTextCards []textCard
	for _, c := range textCards {
		if c.Source == source {
			for _, group := range c.Groups {
				if group == name {
					if details, ok := c.GroupDetails[group]; ok {
						c.Name, c.Color = details.Name, details.Color
					}
					selectedTextCards = append(selectedTextCards, c)
					break
				}
			}
		}
	}
	type seriesKey struct{ host, metric string }
	cardsForChart := func(chart groupChart, field string, smoke bool, presentation *GraphPresentation) []card {
		hosts := make(map[seriesKey]groupSeries, len(chart.Series))
		for _, series := range chart.Series {
			hosts[seriesKey{series.Host, series.Metric}] = series
		}
		var cards []card
		for _, c := range d.cardsForFieldAndSmoke(field, smoke) {
			if series, ok := hosts[seriesKey{c.Host, c.keyMetric}]; c.Source == source && ok {
				c.Name, c.Color = series.Name, series.Color
				if presentation != nil && presentation.FormatY != "" {
					c.Axes.Label = graphFormattedLabel(c.Axes.Label, presentation.FormatY)
					c.Axes.Values = graphValueTicks(c.axisMin, c.axisMax, presentation.FormatY, c.axisHasValues)
				}
				cards = append(cards, c)
			}
		}
		return cards
	}
	type column struct {
		LayoutColumn
		Chart   groupChart
		Cards   []card
		ID      string
		Refresh string
	}
	type row struct {
		Height  float64
		Columns []column
	}
	type chartKey struct {
		field        string
		presentation *GraphPresentation
	}
	charts := map[chartKey]groupChart{{}: selected}
	claimed := make(map[string]bool)
	var rows []row
	for rowIndex, layoutRow := range layoutRows {
		if pending != nil {
			break
		}
		renderRow := row{Height: layoutRow.Height}
		for colIndex, col := range layoutRow.Columns {
			if col.RefreshInterval == 0 && col.DefaultGraph != "" {
				d.mu.RLock()
				graph, found := d.legacyGraphs[col.DefaultGraph]
				d.mu.RUnlock()
				if found && !graph.LegacyUnsupported && legacyConfiguredKind(graph) == col.Kind && len(graph.LegacyIntervals) != 0 {
					interval, err := legacyGraphInterval("", graph.LegacyIntervals)
					if err != nil {
						http.Error(w, "invalid configured graph interval", http.StatusInternalServerError)
						return
					}
					col.RefreshInterval = interval
				}
			}
			key := chartKey{field: col.Field, presentation: col.Presentation}
			chart, exists := charts[key]
			if !exists {
				for _, candidate := range d.groupChartsWithPresentation(col.Field, col.Presentation, col.Field != "" || col.Presentation != nil) {
					if candidate.Source == source && candidate.Name == name {
						chart = candidate
						break
					}
				}
				charts[key] = chart
			}
			cards := cardsForChart(chart, col.Field, col.Kind == "smoke", col.Presentation)
			if col.Kind == "smokestack" {
				sort.SliceStable(cards, func(i, j int) bool { return cards[i].firstSequence < cards[j].firstSequence })
				var selected []card
				for _, c := range cards {
					if !claimed[c.Host] {
						claimed[c.Host] = true
						for _, metric := range cards {
							if metric.Host == c.Host {
								selected = append(selected, metric)
							}
						}
						break
					}
				}
				cards = selected
			}
			renderColumn := column{LayoutColumn: col, Chart: chart, Cards: cards}
			if col.RefreshInterval != 0 {
				if _, err := legacyGraphInterval("", []int{col.RefreshInterval}); err != nil {
					http.Error(w, "invalid configured graph interval", http.StatusInternalServerError)
					return
				}
				data, err := json.Marshal(col)
				if err != nil {
					http.Error(w, "invalid configured graph presentation", http.StatusInternalServerError)
					return
				}
				hash := sha256.Sum256(data)
				renderColumn.ID = fmt.Sprintf("layout-panel-%d-%d-%x", rowIndex, colIndex, hash[:8])
				renderColumn.Refresh = strconv.Itoa(col.RefreshInterval) + "ms"
			}
			renderRow.Columns = append(renderRow.Columns, renderColumn)
		}
		rows = append(rows, renderRow)
	}
	data := struct {
		Source, Name, LayoutName, Title string
		CurrentSource, CurrentGroup     string
		TargetTree                      []TargetNode
		TargetHierarchies               []TargetHierarchyOption
		CurrentHierarchy                string
		CurrentPage                     string
		RefreshNavigation               bool
		HasSmokeCharts                  bool
		HasTimingDiagnostics            bool
		HasPublicStatus                 bool
		HasIncidentHistory              bool
		HasMaintenance                  bool
		SmokeChartsMenu                 string
		Rows                            []row
		TextCards                       []textCard
		Pending                         *pendingSmokeGroup
		IsFragment                      bool
	}{
		Source: source, Name: name, LayoutName: layoutName, Title: title,
		CurrentSource: source, CurrentGroup: name, TargetTree: tree, TargetHierarchies: hierarchies, CurrentHierarchy: hierarchy,
		HasSmokeCharts: hasSmokeCharts, HasTimingDiagnostics: hasTimingDiagnostics, HasPublicStatus: hasPublicStatus, HasIncidentHistory: hasIncidentHistory, HasMaintenance: hasMaintenance, SmokeChartsMenu: smokeChartsMenu,
		Rows: rows, TextCards: selectedTextCards, Pending: pending, IsFragment: templateName == "group-content.html",
	}
	var body bytes.Buffer
	if err := templates.ExecuteTemplate(&body, templateName, data); err != nil {
		http.Error(w, "failed to render group", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
}
