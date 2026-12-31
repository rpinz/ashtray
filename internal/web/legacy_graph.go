package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	LegacyGraphMinInterval = 1000
	LegacyGraphMaxInterval = 3600000
)

func legacyGraphInterval(raw string, intervals []int) (int, error) {
	if len(intervals) == 0 {
		intervals = []int{3000}
	}
	if len(intervals) > 16 {
		return 0, fmt.Errorf("invalid configured graph intervals")
	}
	for _, interval := range intervals {
		if interval < LegacyGraphMinInterval || interval > LegacyGraphMaxInterval {
			return 0, fmt.Errorf("invalid configured graph interval")
		}
	}
	if raw == "" {
		return intervals[0], nil
	}
	requested, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid graph size")
	}
	for _, interval := range intervals {
		if requested == interval {
			return interval, nil
		}
	}
	return intervals[0], nil
}

func renderOverviewReadFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Allow", "GET, HEAD, OPTIONS")
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func legacyConfiguredKind(plot GroupPlot) string {
	switch plot.Kind {
	case "mtr", "smokestack":
		return plot.Kind
	default:
		return "multitarget"
	}
}

// renderLegacyGraphScript supports bounded legacy graph adapters.
// The old endpoint produced D3 JavaScript; this adapter embeds the HTMX view.
func (d *Dashboard) renderLegacyGraphScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Allow", "GET, HEAD, OPTIONS")
	switch r.Method {
	case http.MethodOptions:
		return
	case http.MethodGet, http.MethodHead:
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	query := r.URL.Query()
	source := query.Get("source")
	if source == "" {
		http.Error(w, "source is required", http.StatusBadRequest)
		return
	}
	if _, err := d.groupHistory(source); err != nil {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(source, ".")
	d.mu.RLock()
	kind := d.groupKinds[parts[0]][parts[1]]
	plot := d.groupInspect[parts[0]][parts[1]]
	named, namedFound := d.legacyGraphs[query.Get("config")]
	d.mu.RUnlock()
	graphType := "multitarget"
	if kind == "mtr" {
		graphType = "mtr"
	} else if query.Get("type") == "smokestack" {
		graphType = "smokestack"
	}
	config := query.Get("config")
	if config != "" && namedFound {
		plot = named
	}
	if config != "" && config == plot.GraphName && (plot.LegacyUnsupported ||
		(kind == "mtr") != (plot.Kind == "mtr")) {
		http.Error(w, "unsupported legacy graph config", http.StatusNotImplemented)
		return
	}
	custom := config != "" && config == plot.GraphName
	if custom {
		graphType = legacyConfiguredKind(plot)
	}
	if (query.Get("type") != "" && query.Get("type") != graphType) ||
		(config != "" && config != graphType && !custom) ||
		(query.Get("fit") != "" && query.Get("fit") != "yes" && query.Get("fit") != "no") {
		http.Error(w, "unsupported legacy graph options; use /group", http.StatusNotImplemented)
		return
	}
	for key := range query {
		switch key {
		case "source", "type", "targets", "config", "fit", "id", "size":
		default:
			http.Error(w, "unsupported legacy graph option: "+key, http.StatusNotImplemented)
			return
		}
	}
	var intervals []int
	if custom {
		intervals = plot.LegacyIntervals
	}
	interval, err := legacyGraphInterval(query.Get("size"), intervals)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(query.Get("id")) > 256 {
		http.Error(w, "invalid graph id", http.StatusBadRequest)
		return
	}
	if _, err := legacyGraphTargets(query.Get("targets")); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	values := url.Values{"source": {source}, "targets": {query.Get("targets")}, "type": {graphType}}
	if custom {
		values.Set("config", config)
	}
	fit := query.Get("fit") == "yes"
	viewURL := "/legacy-graph-view?" + values.Encode() + "&size=" + strconv.Itoa(interval)
	if fit {
		viewURL += "&fit=yes"
	}
	encodedURL, _ := json.Marshal(viewURL)
	encodedID, _ := json.Marshal(query.Get("id"))
	height := "250px"
	if fit {
		height = "100%"
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = fmt.Fprintf(w, `(function(){const script=document.currentScript;if(!script)return;const frame=document.createElement("iframe");frame.src=%s;frame.title="Ashtray target graph";frame.style.cssText="width:100%%;height:%s;border:0";const id=%s;if(id)frame.id=id;script.parentNode.insertBefore(frame,script.nextSibling)})();`, encodedURL, height, encodedID)
}

func legacyGraphTargets(value string) (map[string]bool, error) {
	if value == "all" {
		return nil, nil
	}
	if value == "" || len(value) > 4096 {
		return nil, fmt.Errorf("invalid graph targets")
	}
	parts := strings.Split(value, ",")
	if len(parts) > 128 {
		return nil, fmt.Errorf("too many graph targets")
	}
	selected := make(map[string]bool, len(parts))
	for _, target := range parts {
		if target == "" || selected[target] || target == "all" {
			return nil, fmt.Errorf("invalid graph targets")
		}
		selected[target] = true
	}
	return selected, nil
}

func (d *Dashboard) renderLegacyGraphFragment(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	source := r.URL.Query().Get("source")
	histories, err := d.groupHistory(source)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(source, ".")
	d.mu.RLock()
	kind := d.groupKinds[parts[0]][parts[1]]
	plot := d.groupInspect[parts[0]][parts[1]]
	named, namedFound := d.legacyGraphs[r.URL.Query().Get("config")]
	d.mu.RUnlock()
	graphType := r.URL.Query().Get("type")
	if graphType == "" {
		graphType = "multitarget"
		if kind == "mtr" {
			graphType = "mtr"
		}
	}
	if (kind == "mtr" && graphType != "mtr") ||
		(kind != "mtr" && graphType != "multitarget" && graphType != "smokestack") {
		http.Error(w, "unsupported legacy graph type", http.StatusNotImplemented)
		return
	}
	config := r.URL.Query().Get("config")
	if config != "" && namedFound {
		plot = named
	}
	if config != "" && (config != plot.GraphName || plot.LegacyUnsupported ||
		(kind == "mtr") != (plot.Kind == "mtr") ||
		graphType != legacyConfiguredKind(plot)) {
		http.Error(w, "unsupported legacy graph config", http.StatusNotImplemented)
		return
	}
	var intervals []int
	if config != "" {
		intervals = plot.LegacyIntervals
	}
	interval, err := legacyGraphInterval(r.URL.Query().Get("size"), intervals)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	refresh := strconv.Itoa(interval) + "ms"
	if interval%1000 == 0 {
		refresh = strconv.Itoa(interval/1000) + "s"
	}
	targets := r.URL.Query().Get("targets")
	// Older direct links to this adapter display all targets.
	if !r.URL.Query().Has("targets") {
		targets = "all"
	}
	selected, err := legacyGraphTargets(targets)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	fit := r.URL.Query().Get("fit")
	if fit != "" && fit != "yes" && fit != "no" {
		http.Error(w, "invalid graph fit", http.StatusBadRequest)
		return
	}
	chart := groupChart{Source: parts[0], Name: parts[1], Field: "avg"}
	chart.Axes.Label = "Latency (ms)"
	chart.Axes.Values = graphValueTicks(0, 1, "", false)
	chart.Axes.TimeNotice = "Time unavailable"
	field, presentation := "avg", &GraphPresentation{}
	if config != "" {
		field, presentation = plot.Field, plot.Presentation
	}
	for _, candidate := range d.groupChartsWithTargets(field, presentation, true, selected) {
		if candidate.Source == parts[0] && candidate.Name == parts[1] {
			chart = candidate
			break
		}
		if config != "" {
			chart.DisableInspect, chart.InspectLayout = plot.DisableInspect, plot.InspectLayout
		}
	}
	if graphType == "mtr" {
		chart.Kind = "mtr"
		routes := chart.MTR[:0]
		for _, route := range chart.MTR {
			if selected == nil || selected[route.Host] {
				routes = append(routes, route)
				break
			}
		}
		chart.MTR = routes
	}
	var stack legacySmokestack
	if graphType == "smokestack" {
		stack, err = makeLegacySmokestack(histories, selected)
		if err != nil {
			http.Error(w, "invalid smokestack samples: "+err.Error(), http.StatusUnprocessableEntity)
			return
		}
	}
	view := struct {
		Source, Targets, Type, Config string
		Size                          int
		Refresh                       string
		Fit                           bool
		Chart                         groupChart
		Stack                         legacySmokestack
	}{source, targets, graphType, config, interval, refresh, fit == "yes", chart, stack}
	name := "legacy-graph-page.html"
	w.Header().Add("Vary", "HX-Request")
	if r.Header.Get("HX-Request") == "true" {
		name = "legacy-graph-fragment.html"
	}
	var body bytes.Buffer
	if err := templates.ExecuteTemplate(&body, name, view); err != nil {
		http.Error(w, "failed to render graph", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
}
