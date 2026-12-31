package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

// SmokeChart configures a native latest-sample ranking.
type SmokeChart struct {
	Menu, Title, Sorter, Format string
	Entries                     int
}

var smokeChartFormat = regexp.MustCompile(`^(?:[^%]|%%)*%[0-9]?(?:\.[0-9])?[eEfFgG](?:[^%]|%%)*$`)

// ConfigureSmokeChartHeading sets the optional charts menu and page title.
func (d *Dashboard) ConfigureSmokeChartHeading(menu, title string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.smokeChartsMenu, d.smokeChartsTitle = menu, title
}

// ConfigureSmokeCharts validates and atomically replaces native chart definitions.
func (d *Dashboard) ConfigureSmokeCharts(charts []SmokeChart) error {
	result := append([]SmokeChart(nil), charts...)
	if len(result) > 64 {
		return fmt.Errorf("too many smoke charts")
	}
	for i := range result {
		chart := &result[i]
		switch chart.Sorter {
		case "StdDev", "Max", "Loss", "Median":
		default:
			return fmt.Errorf("unsupported smoke chart sorter %q", chart.Sorter)
		}
		if chart.Menu == "" || chart.Title == "" || chart.Entries < 0 || chart.Entries > 1000 {
			return fmt.Errorf("invalid smoke chart %q", chart.Menu)
		}
		if chart.Entries == 0 {
			chart.Entries = 3
		}
		if len(chart.Format) > 256 || (chart.Format != "" && !smokeChartFormat.MatchString(chart.Format)) {
			return fmt.Errorf("unsupported smoke chart format for %q", chart.Menu)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.smokeCharts = result
	return nil
}

// ConfigureSmokeChartHistory atomically replaces chart-only samples recovered
// from configured native target RRDs. It does not update live dashboard state.
func (d *Dashboard) ConfigureSmokeChartHistory(messages []message.Message) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	result := make(map[targetKey]sample)
	maximum := len(d.smokeHosts) + len(d.remoteSmoke)
	for i, msg := range messages {
		if msg.Type != "fping" || msg.Source == "" || math.IsNaN(msg.TS) || math.IsInf(msg.TS, 0) || msg.TS <= 0 || msg.TS > 253402300799 || len(msg.Data) == 0 {
			return fmt.Errorf("chart history message %d: invalid type, source, timestamp or data", i)
		}
		for j, row := range msg.Data {
			host, value, err := parseDashboardPing(row, msg.TS, 0)
			if err != nil {
				return fmt.Errorf("chart history message %d row %d: %w", i, j, err)
			}
			key := targetKey{source: msg.Source, host: host}
			if d.smokeHosts[msg.Source] != host {
				if _, exists := d.remoteSmoke[key]; !exists {
					return fmt.Errorf("chart history message %d row %d: unconfigured source or host", i, j)
				}
			}
			if _, exists := result[key]; exists {
				return fmt.Errorf("chart history message %d row %d: duplicate source and host", i, j)
			}
			if _, _, valid := smokeChartValue("Loss", smokeChartSample{Raw: value.raw, Loss: value.loss}); !valid {
				return fmt.Errorf("chart history message %d row %d: invalid ping count, data or loss", i, j)
			}
			result[key] = value
			if len(result) > maximum {
				return fmt.Errorf("too many chart history samples")
			}
		}
	}
	d.smokeChartHistory = result
	return nil
}

type smokeChartSample struct {
	Source, Host, Label string
	Timestamp           float64
	Raw                 json.RawMessage
	Loss                float64
	Persisted           bool
}

type smokeChartEntry struct {
	Source, Host, Label, Updated, Value string
	Rank                                float64
	ZeroSentinel                        bool
	Persisted                           bool
}

type smokeChartView struct {
	SmokeChart
	Entries     []smokeChartEntry
	Unavailable []smokeChartSample
}

func smokeChartValue(sorter string, sample smokeChartSample) (value, rank float64, ok bool) {
	var row struct {
		Count  json.Number `json:"cnt"`
		Data   []float64   `json:"data"`
		Median *float64    `json:"median"`
	}
	if json.Unmarshal(sample.Raw, &row) != nil {
		return 0, 0, false
	}
	count, err := row.Count.Int64()
	if err != nil || count < 1 || count > 1000 || len(row.Data) > int(count) ||
		math.IsNaN(sample.Loss) || math.IsInf(sample.Loss, 0) || sample.Loss < 0 || sample.Loss > 1 {
		return 0, 0, false
	}
	lost := count - int64(len(row.Data))
	if math.Abs(sample.Loss-float64(lost)/float64(count)) > 1e-8 {
		return 0, 0, false
	}
	for _, v := range row.Data {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return 0, 0, false
		}
	}
	switch sorter {
	case "Loss":
		value = float64(lost)
	case "Median":
		if row.Median == nil || math.IsNaN(*row.Median) || math.IsInf(*row.Median, 0) || *row.Median < 0 {
			return 0, 0, false
		}
		value = *row.Median / 1000
	case "Max":
		if len(row.Data) == 0 {
			return 0, 0, false
		}
		for _, ping := range row.Data {
			value = math.Max(value, ping/1000)
		}
	case "StdDev":
		if len(row.Data) == 0 {
			return 0, 0, false
		}
		var mean, square float64
		for i, ping := range row.Data {
			delta := ping/1000 - mean
			mean += delta / float64(i+1)
			square += delta * (ping/1000 - mean)
		}
		value = math.Sqrt(math.Max(square/float64(len(row.Data)), 0))
	default:
		return 0, 0, false
	}
	if math.IsInf(value, 0) || math.IsNaN(value) {
		return 0, 0, false
	}
	rank = value
	if value == 0 && sorter != "StdDev" {
		rank = -1
	}
	return value, rank, true
}

func (d *Dashboard) smokeChartLatestLocked(key targetKey, item *smokeChartSample) {
	value, found := d.smokeChartHistory[key]
	persisted := found
	for _, current := range d.targets[key] {
		if !found || current.ts >= value.ts {
			value, found, persisted = current, true, false
		}
	}
	if found {
		item.Raw, item.Loss, item.Timestamp, item.Persisted = append(json.RawMessage(nil), value.raw...), value.loss, value.ts, persisted
	}
}

func (d *Dashboard) renderSmokeCharts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	d.mu.RLock()
	charts := append([]SmokeChart(nil), d.smokeCharts...)
	title := d.smokeChartsTitle
	_, hidden, _, _ := d.visibleTargetTreeLocked("")
	var samples []smokeChartSample
	for source, host := range d.smokeHosts {
		if hidden[source] || host == "" {
			continue
		}
		label := d.labels[targetKey{source: source, host: host}].Name
		if label == "" {
			label = host
		}
		item := smokeChartSample{Source: source, Host: host, Label: label}
		d.smokeChartLatestLocked(targetKey{source: source, host: host}, &item)
		samples = append(samples, item)
	}
	for key, remote := range d.remoteSmoke {
		if hidden[key.source] || hidden[remote.LocalSource] {
			continue
		}
		label := d.labels[targetKey{source: remote.LocalSource, host: remote.Host}].Name
		if label == "" {
			label = remote.Host
		}
		item := smokeChartSample{Source: key.source, Host: key.host, Label: label + " / " + remote.Sender}
		d.smokeChartLatestLocked(key, &item)
		samples = append(samples, item)
	}
	d.mu.RUnlock()
	if len(charts) == 0 {
		http.NotFound(w, r)
		return
	}
	if title == "" {
		title = "Charts"
	}
	sort.Slice(samples, func(i, j int) bool {
		if samples[i].Source == samples[j].Source {
			return samples[i].Host < samples[j].Host
		}
		return samples[i].Source < samples[j].Source
	})
	views := make([]smokeChartView, 0, len(charts))
	for _, chart := range charts {
		view := smokeChartView{SmokeChart: chart}
		for _, sample := range samples {
			value, rank, ok := smokeChartValue(chart.Sorter, sample)
			if !ok {
				view.Unavailable = append(view.Unavailable, sample)
				continue
			}
			display := strconv.FormatFloat(value, 'g', 4, 64)
			if chart.Format != "" {
				display = fmt.Sprintf(chart.Format, value)
			} else if chart.Sorter == "Loss" {
				display += " packets"
			} else {
				display += " s"
			}
			updated := "time unavailable"
			if sample.Timestamp >= -62135596800 && sample.Timestamp <= 253402300799 {
				updated = time.Unix(int64(sample.Timestamp), 0).UTC().Format(time.RFC3339)
			}
			view.Entries = append(view.Entries, smokeChartEntry{
				Source: sample.Source, Host: sample.Host, Label: sample.Label,
				Updated: updated,
				Value:   display, Rank: rank, ZeroSentinel: rank < 0, Persisted: sample.Persisted,
			})
		}
		sort.SliceStable(view.Entries, func(i, j int) bool { return view.Entries[i].Rank > view.Entries[j].Rank })
		if len(view.Entries) > chart.Entries {
			view.Entries = view.Entries[:chart.Entries]
		}
		views = append(views, view)
	}
	var body bytes.Buffer
	navigation, _ := d.navigation("", "", "", "charts")
	if err := templates.ExecuteTemplate(&body, "smoke-charts.html", struct {
		Title  string
		Charts []smokeChartView
		Nav    navigationView
	}{title, views, navigation}); err != nil {
		http.Error(w, "failed to render charts", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
}
