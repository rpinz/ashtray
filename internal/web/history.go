package web

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
)

// HistorySeries represents regularly spaced historical values; NaN means missing.
// SampleOffset is the number of seconds from From to the first value.
type HistorySeries struct {
	From, Until, Step int64
	SampleOffset      int64
	Values            []float64
}

// HistoryFetcher retrieves history using the latest stored row for the requested field.
type HistoryFetcher func(ctx context.Context, source, host, field, from string, row map[string]any) (HistorySeries, error)

func pingHistoryField(field string) bool {
	switch field {
	case "avg", "min", "max", "last", "loss", "cnt", "median":
		return true
	default:
		return false
	}
}

// ConfigureHistory enables historical queries for the specified source fields.
func (d *Dashboard) ConfigureHistory(fields map[string]map[string]bool, fetch HistoryFetcher) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.historyFields = fields
	d.history = fetch
}

func (d *Dashboard) renderHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	source, host, field := r.URL.Query().Get("source"), r.URL.Query().Get("host"), r.URL.Query().Get("field")
	span := r.URL.Query().Get("range")
	if span == "" {
		span = "1h"
	}
	if span != "1h" && span != "1d" && span != "7d" {
		http.Error(w, "unsupported history range", http.StatusBadRequest)
		return
	}
	d.mu.RLock()
	allowed := d.historyFields[source][field]
	metricHistory := d.targets[targetKey{source: source, host: host, metric: field}]
	pingHistory := d.targets[targetKey{source: source, host: host}]
	fetch := d.history
	var raw json.RawMessage
	if len(metricHistory) > 0 {
		raw = metricHistory[len(metricHistory)-1].raw
	} else if pingHistoryField(field) && len(pingHistory) > 0 {
		raw = pingHistory[len(pingHistory)-1].raw
	}
	d.mu.RUnlock()
	if !allowed || raw == nil || fetch == nil {
		http.NotFound(w, r)
		return
	}
	var row map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&row); err != nil {
		logging.Printf("vodka", "ERROR", "historical data %q %q %q: invalid stored row: %v", source, host, field, err)
		http.Error(w, "historical data unavailable", http.StatusBadGateway)
		return
	}
	series, err := fetch(r.Context(), source, host, field, "-"+span, row)
	if err != nil {
		logging.Printf("vodka", "ERROR", "historical data %q %q %q: %v", source, host, field, err)
		http.Error(w, "historical data unavailable", http.StatusBadGateway)
		return
	}
	if series.Step <= 0 || series.Until < series.From || series.SampleOffset < 0 ||
		series.From > math.MaxInt64-series.SampleOffset {
		http.Error(w, "invalid historical data", http.StatusBadGateway)
		return
	}
	first := series.From + series.SampleOffset
	last := first
	if len(series.Values) > 1 {
		count := int64(len(series.Values) - 1)
		if series.Step > math.MaxInt64/count || first > math.MaxInt64-series.Step*count {
			http.Error(w, "invalid historical data", http.StatusBadGateway)
			return
		}
		last += series.Step * count
	}
	if len(series.Values) > 0 && last > series.Until {
		http.Error(w, "invalid historical data", http.StatusBadGateway)
		return
	}
	history := make([]sample, len(series.Values))
	for i, value := range series.Values {
		if math.IsNaN(value) {
			continue
		}
		if math.IsInf(value, 0) {
			http.Error(w, "invalid historical data", http.StatusBadGateway)
			return
		}
		history[i] = sample{avg: value, min: value, max: value, hasLatency: true}
	}
	lines, _ := chart(history)
	view := struct {
		Source, Host, Field, Range, From, Until string
		Nav                                     navigationView
		Lines                                   []string
		Ranges                                  []string
		Axes                                    graphAxes
	}{
		Source: source, Host: host, Field: field, Range: span,
		From:  time.Unix(series.From, 0).UTC().Format(time.RFC3339),
		Until: time.Unix(series.Until, 0).UTC().Format(time.RFC3339), Lines: lines, Ranges: []string{"1h", "1d", "7d"},
	}
	view.Nav, _ = d.navigation("", source, "targets", "")
	minimum, maximum, hasValues := graphSampleBounds(history)
	view.Axes.Label = graphValueLabel(field, len(metricHistory) > 0)
	view.Axes.Values = graphValueTicks(minimum, maximum, "", hasValues)
	view.Axes.Times, view.Axes.TimeNotice = graphTimeTicks(float64(first), float64(last), len(series.Values) > 0)
	var body bytes.Buffer
	name := "history.html"
	w.Header().Add("Vary", "HX-Request")
	if r.Header.Get("HX-Request") != "true" {
		name = "history-page.html"
	}
	if err := templates.ExecuteTemplate(&body, name, view); err != nil {
		logging.Printf("vodka", "ERROR", "render historical data: %v", err)
		http.Error(w, "failed to render historical data", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
}
