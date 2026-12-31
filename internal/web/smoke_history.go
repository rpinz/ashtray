package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/smokeping"
)

type SmokeHistoryPoint struct {
	Uptime, Loss, Median float64
	Pings                []float64
}

type SmokeHistorySeries struct {
	From, Until, Step              int64
	Points                         []SmokeHistoryPoint
	StatisticsPoints               []SmokeHistoryPoint
	StatisticsFrom, StatisticsStep int64
	GraphStats                     *SmokeGraphStatistics
	DetailStats                    *SmokeDetailStatistics
	UptimeAvailable                bool
}

type SmokeGraphStatistics struct {
	MedianAverage, ReplyDeviationAverage float64
}

type SmokeDetailStatistics struct {
	MedianAverage, MedianMinimum, MedianMaximum, MedianLast float64
	LossAverage, LossMinimum, LossMaximum, LossLast         float64
	UptimeLast                                              float64
}

// SmokeHistoryFetcher uses a zero end timestamp for a range ending now.
type SmokeHistoryFetcher func(context.Context, string, string, string, int64, map[string]any) (SmokeHistorySeries, error)

// SmokeOverviewHistoryFetcher fetches history consolidated to a graph width.
type SmokeOverviewHistoryFetcher func(context.Context, string, string, string, int64, map[string]any, int) (SmokeHistorySeries, error)

func (d *Dashboard) ConfigureSmokeOverviewHistory(fetch SmokeOverviewHistoryFetcher) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.smokeOverviewHistory = fetch
}

// ConfigureSmokeDetailHistory sets the optional detail-specific history fetcher.
func (d *Dashboard) ConfigureSmokeDetailHistory(fetch SmokeHistoryFetcher) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.smokeDetailHistory = fetch
}

// ConfigureSmokePlotHistory sets the optional width-consolidated comparison fetcher.
func (d *Dashboard) ConfigureSmokePlotHistory(fetch SmokeOverviewHistoryFetcher) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.smokePlotHistory = fetch
}

type SmokeHistoryRange struct {
	Label, Range string
}

// ConfigureSmokeHistoryPresentation sets the native detail graph choices.
func (d *Dashboard) ConfigureSmokeHistoryPresentation(ranges []SmokeHistoryRange, width, height int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.smokeRanges = append([]SmokeHistoryRange(nil), ranges...)
	d.smokeWidth, d.smokeHeight = width, height
}

// ConfigureSmokeDetailMaxRTT sets the detail graph scale limit in seconds.
func (d *Dashboard) ConfigureSmokeDetailMaxRTT(seconds float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.detailMaxRTT = seconds
}

// ConfigureSmokeDetailLogarithmic enables the logarithmic detail axis.
func (d *Dashboard) ConfigureSmokeDetailLogarithmic(enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.detailLogarithmic = enabled
}

// ConfigureSmokeUnisonTolerance sets the outlier threshold for shared scales.
func (d *Dashboard) ConfigureSmokeUnisonTolerance(tolerance float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.unisonTolerance = tolerance
}

// ConfigureSmokeCaptionFormats sets bounded strftime formats for native graphs.
func (d *Dashboard) ConfigureSmokeCaptionFormats(overview, detail string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.overviewTimeFormat, d.detailTimeFormat = overview, detail
}

// ConfigureSmokeNoDataColor sets the detail graph's missing-data background.
func (d *Dashboard) ConfigureSmokeNoDataColor(color *[3]byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.detailNoDataColor = ""
	if color != nil {
		d.detailNoDataColor = fmt.Sprintf("#%02x%02x%02x", color[0], color[1], color[2])
	}
}

// ConfigureSmokeLossBackground enables native default loss threshold shading.
func (d *Dashboard) ConfigureSmokeLossBackground(enabled bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.detailLossBackground = enabled
}

// ConfigureSmokeLossColors sets native detail loss thresholds.
func (d *Dashboard) ConfigureSmokeLossColors(colors []smokeping.DetailLossColor) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.detailLossColors = append([]smokeping.DetailLossColor(nil), colors...)
}

// ConfigureSmokeUptimeColors sets native dynamic-address uptime thresholds.
func (d *Dashboard) ConfigureSmokeUptimeColors(colors []smokeping.DetailUptimeColor) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.detailUptimeColors = append([]smokeping.DetailUptimeColor(nil), colors...)
}

// RemoteSmokeTarget links a configured local target to a sender's dashboard.
type RemoteSmokeTarget struct {
	Source, LocalSource, Host, Sender, Location, LatestSample string
	// SenderIdentity is the configured sender name; Sender is its display label.
	SenderIdentity  string
	History         bool
	Freshness       *smokeping.SenderFreshness
	FreshnessStatus smokeping.SenderFreshnessStatus
}

// ConfigureRemoteSmokeTargets registers remote target identities and links.
func (d *Dashboard) ConfigureRemoteSmokeTargets(targets []RemoteSmokeTarget) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.remoteSmoke = make(map[targetKey]RemoteSmokeTarget, len(targets))
	d.remoteLinks = make(map[targetKey][]RemoteSmokeTarget)
	d.remoteTreeLinks = make(map[string][]RemoteSmokeTarget)
	for _, target := range targets {
		d.remoteSmoke[targetKey{source: target.Source, host: target.Host}] = target
		key := targetKey{source: target.LocalSource, host: target.Host}
		d.remoteLinks[key] = append(d.remoteLinks[key], target)
		d.remoteTreeLinks[target.LocalSource] = append(d.remoteTreeLinks[target.LocalSource], target)
	}
}

// ConfigureSmokeHistory enables RRD-backed smoke history for selected sources.
func (d *Dashboard) ConfigureSmokeHistory(sources map[string]bool, fetch SmokeHistoryFetcher) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.smokeSources, d.smokeHistory = sources, fetch
}

// ConfigureSmokeHistoryHosts identifies fixed native targets whose history can be read before a sample arrives.
func (d *Dashboard) ConfigureSmokeHistoryHosts(hosts map[string]string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.smokeHosts = make(map[string]string, len(hosts))
	for source, host := range hosts {
		d.smokeHosts[source] = host
	}
}

func smokeHistoryChart(points []SmokeHistoryPoint) ([]smokeColumn, bool) {
	return smokeHistoryChartWithMax(points, 0)
}

func smokeHistoryChartWithMax(points []SmokeHistoryPoint, limit float64) ([]smokeColumn, bool) {
	return smokeHistoryChartWithScale(points, limit, false)
}

func smokeLogBounds(maximum float64) (float64, float64) {
	minimum := 0.1
	if maximum > 10 {
		minimum = 1
	}
	if maximum < minimum {
		minimum = maximum * 0.99
		if minimum == 0 || minimum == maximum {
			minimum, maximum = math.SmallestNonzeroFloat64, 2*math.SmallestNonzeroFloat64
		}
	} else if maximum == minimum {
		maximum *= 1.01
	}
	return minimum, maximum
}

// Normalize subnormals before logarithm and exponentiation to retain finite axes.
func smokeLog(value float64) float64 {
	mantissa, exponent := math.Frexp(value)
	return math.Log(mantissa) + float64(exponent)*math.Ln2
}

func smokeExp(value float64) float64 {
	exponent := int(math.Floor(value / math.Ln2))
	return math.Ldexp(math.Exp(value-float64(exponent)*math.Ln2), exponent)
}

func smokeHistoryChartWithScale(points []SmokeHistoryPoint, limit float64, logarithmic bool) ([]smokeColumn, bool) {
	maximum := 0.0
	count := -1
	for _, point := range points {
		if count < 0 {
			count = len(point.Pings)
		}
		if len(point.Pings) != count || count < 1 || count > 1000 ||
			(!math.IsNaN(point.Loss) && (math.IsInf(point.Loss, 0) || point.Loss < 0 || point.Loss > 1)) {
			return nil, false
		}
		values := append([]float64{point.Median}, point.Pings...)
		for _, v := range values {
			if !math.IsNaN(v) {
				if math.IsInf(v, 0) || v < 0 {
					return nil, false
				}
				maximum = math.Max(maximum, v)
			}
		}
	}
	if maximum == 0 {
		maximum = 1
	}
	if limit > 0 && maximum > limit {
		maximum = limit
	}
	format := func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }
	y := func(v float64) string { return format(90 - math.Min(fraction(v, 0, maximum), 1e6)*85) }
	if logarithmic {
		minimum, upper := smokeLogBounds(maximum)
		low, span := smokeLog(minimum), smokeLog(upper)-smokeLog(minimum)
		y = func(v float64) string {
			value := (smokeLog(math.Max(v, minimum)) - low) / span
			return format(90 - math.Min(value, 1e6)*85)
		}
	}
	columns := make([]smokeColumn, 0, len(points))
	for i, point := range points {
		x := 0.0
		if len(points) > 1 {
			x = float64(i) * 300 / float64(len(points)-1)
		}
		column := smokeColumn{X: format(x), LossX: format(math.Max(0, math.Min(298, x-1)))}
		left, right := 0.0, 300.0
		if len(points) > 1 {
			spacing := 300 / float64(len(points)-1)
			left = math.Max(0, x-spacing/2)
			right = math.Min(300, x+spacing/2)
		}
		column.LossPlotX = strconv.FormatFloat(left, 'f', 6, 64)
		column.LossPlotWidth = strconv.FormatFloat(right-left, 'f', 6, 64)
		if !math.IsNaN(point.Loss) {
			column.HasLoss, column.LossHeight = true, format(point.Loss*8)
			column.LossPlotY, column.LossPlotHeight = format(100-point.Loss*100), format(point.Loss*100)
		}
		if !math.IsNaN(point.Median) {
			column.HasMedian, column.Median = true, y(point.Median)
		}
		if count >= 3 {
			for j := 0; j < count/2; j++ {
				low, high := point.Pings[j], point.Pings[count-1-j]
				if !math.IsNaN(low) && !math.IsNaN(high) {
					column.Layers = append(column.Layers, smokeLayer{Low: y(low), High: y(high)})
				}
			}
		}
		columns = append(columns, column)
	}
	return columns, true
}

type smokeHistorySummary struct {
	Maximum, HalfMaximum, LatestMedian, LatestLoss string
	AverageMedian, MinimumMedian, MaximumMedian    string
	AverageLoss, MinimumLoss, MaximumLoss          string
	MedianDeviation, MedianDeviationRatio          string
	Intervals, MedianIntervals, LossIntervals      int
	Axis                                           [5]string
	Scale, Floor                                   float64
	MedianMaximum                                  float64
	MedianLines                                    []string
	HasLatency, HasMedian                          bool
}

type smokeHistoryInspection struct {
	X, Width, Center, Description string
	Index                         int
}

func formatSmokeValue(value float64, precision int) string {
	fixed := strconv.FormatFloat(value, 'f', precision, 64)
	if value != 0 && fixed == strconv.FormatFloat(0, 'f', precision, 64) {
		return strconv.FormatFloat(value, 'g', 4, 64)
	}
	return fixed
}

type smokeTimeTick struct {
	X, Percent, Date, Time, Timestamp string
	First, Last                       bool
}

func makeSmokeTimeTick(stamp time.Time, position float64, first, last bool) smokeTimeTick {
	stamp = stamp.UTC()
	return smokeTimeTick{
		X: strconv.FormatFloat(position*300, 'f', 2, 64), Percent: strconv.FormatFloat(position*100, 'f', 3, 64),
		Date: stamp.Format("2006-01-02"), Time: stamp.Format("15:04:05"),
		Timestamp: stamp.Format(time.RFC3339), First: first, Last: last,
	}
}

func smokeSampleTicks(history []sample, proportional bool) []smokeTimeTick {
	n := len(history)
	if n > 5 {
		n = 5
	}
	var ticks []smokeTimeTick
	for i := 0; i < n; i++ {
		index, position := 0, 0.0
		if n > 1 {
			index = i * (len(history) - 1) / (n - 1)
			position = float64(index) / float64(len(history)-1)
			if proportional {
				first, last := history[0].ts, history[len(history)-1].ts
				if last > first {
					position = fraction(history[index].ts, first, last)
				} else {
					position = 0
				}
			}
		}
		percent := strconv.FormatFloat(position*100, 'f', 3, 64)
		if len(ticks) > 0 && ticks[len(ticks)-1].Percent == percent {
			if i == n-1 && len(ticks) > 1 {
				ticks[len(ticks)-1].Last = true
			}
			continue
		}
		ticks = append(ticks, makeSmokeTimeTick(time.Unix(int64(history[index].ts), 0), position, i == 0, i == n-1 && n > 1))
	}
	return ticks
}

func smokeTimeTicks(series SmokeHistorySeries) ([]smokeTimeTick, bool) {
	count := len(series.Points)
	if series.Step <= 0 || series.Until < series.From {
		return nil, false
	}
	if count == 0 {
		return nil, true
	}
	if int64(count) > math.MaxInt64/series.Step {
		return nil, false
	}
	span := int64(count) * series.Step
	if series.From > math.MaxInt64-span || series.From+span > series.Until {
		return nil, false
	}
	n := count
	if n > 5 {
		n = 5
	}
	ticks := make([]smokeTimeTick, 0, n)
	for i := 0; i < n; i++ {
		index := 0
		if n > 1 {
			index = i * (count - 1) / (n - 1)
		}
		stamp := time.Unix(series.From+int64(index+1)*series.Step, 0)
		position := 0.0
		if count > 1 {
			position = float64(index) / float64(count-1)
		}
		ticks = append(ticks, makeSmokeTimeTick(stamp, position, i == 0, i == n-1 && n > 1))
	}
	return ticks, true
}

const maxSmokeInspectionPoints = 2048

func inspectSmokeHistory(series SmokeHistorySeries, columns []smokeColumn) ([]smokeHistoryInspection, bool) {
	total := len(series.Points)
	count := total
	if count > maxSmokeInspectionPoints {
		count = maxSmokeInspectionPoints
	}
	pointIndex := func(i int) int {
		if count < 2 {
			return 0
		}
		return int(int64(i) * int64(total-1) / int64(count-1))
	}
	stamp := series.From
	result := make([]smokeHistoryInspection, 0, count)
	selected := 0
	for i, point := range series.Points {
		if stamp > math.MaxInt64-series.Step {
			return nil, false
		}
		stamp += series.Step
		if stamp > series.Until {
			return nil, false
		}
		if selected >= count || i != pointIndex(selected) {
			continue
		}
		median, loss := "unknown", "unknown"
		if !math.IsNaN(point.Median) {
			median = formatSmokeValue(point.Median, 2) + " ms"
		}
		if !math.IsNaN(point.Loss) {
			loss = formatSmokeValue(point.Loss*100, 1) + "%"
		}
		left, right := 0.0, 300.0
		if total > 1 {
			scale := 300 / float64(total-1)
			if selected > 0 {
				left = (float64(pointIndex(selected-1)) + float64(i)) / 2 * scale
			}
			if selected+1 < count {
				right = (float64(pointIndex(selected+1)) + float64(i)) / 2 * scale
			}
		}
		result = append(result, smokeHistoryInspection{
			X: strconv.FormatFloat(left, 'f', 6, 64), Width: strconv.FormatFloat(right-left, 'f', 6, 64), Center: columns[i].X,
			Description: time.Unix(stamp, 0).UTC().Format(time.RFC3339) + " UTC - median " + median + ", loss " + loss,
			Index:       selected,
		})
		selected++
	}
	return result, true
}

func summarizeSmokeHistory(points []SmokeHistoryPoint, columns []smokeColumn) smokeHistorySummary {
	summary := smokeHistorySummary{
		LatestMedian: "—", LatestLoss: "—", AverageMedian: "—", MinimumMedian: "—", MaximumMedian: "—",
		AverageLoss: "—", MinimumLoss: "—", MaximumLoss: "—", MedianDeviation: "—", MedianDeviationRatio: "—",
		Intervals: len(points),
	}
	median := smokeIntervalStatistics(points, func(point SmokeHistoryPoint) float64 { return point.Median })
	loss := smokeIntervalStatistics(points, func(point SmokeHistoryPoint) float64 { return point.Loss })
	summary.MedianIntervals, summary.LossIntervals = median.Count, loss.Count
	if median.Count > 0 {
		summary.AverageMedian = formatSmokeValue(median.Average, 2) + " ms"
		summary.MinimumMedian = formatSmokeValue(median.Minimum, 2) + " ms"
		summary.MaximumMedian = formatSmokeValue(median.Maximum, 2) + " ms"
		summary.MedianDeviation = formatSmokeValue(median.Deviation, 2) + " ms"
		if median.Deviation > 0 {
			ratio := median.Average / median.Deviation
			if !math.IsInf(ratio, 0) && !math.IsNaN(ratio) {
				summary.MedianDeviationRatio = formatSmokeValue(ratio, 2)
			}
		}
	}
	if loss.Count > 0 {
		summary.AverageLoss = formatSmokeValue(loss.Average*100, 1) + "%"
		summary.MinimumLoss = formatSmokeValue(loss.Minimum*100, 1) + "%"
		summary.MaximumLoss = formatSmokeValue(loss.Maximum*100, 1) + "%"
	}
	maximum := 0.0
	for _, point := range points {
		if !math.IsNaN(point.Median) {
			summary.HasMedian = true
			summary.MedianMaximum = math.Max(summary.MedianMaximum, point.Median)
		}
		for _, v := range append([]float64{point.Median}, point.Pings...) {
			if !math.IsNaN(v) {
				summary.HasLatency = true
				maximum = math.Max(maximum, v)
			}
		}
	}
	if len(points) > 0 {
		last := points[len(points)-1]
		if !math.IsNaN(last.Median) {
			summary.LatestMedian = formatSmokeValue(last.Median, 2) + " ms"
		}
		if !math.IsNaN(last.Loss) {
			summary.LatestLoss = formatSmokeValue(last.Loss*100, 1) + "%"
		}
	}
	if maximum == 0 {
		maximum = 1
	}
	summary.setScale(maximum)
	summary.MedianLines = smokeMedianLines(columns)
	return summary
}

type smokeIntervalStats struct {
	Average, Minimum, Maximum, Deviation float64
	Count                                int
}

// These summarize fetched AVERAGE intervals, not extrema from MIN/MAX archives.
func smokeIntervalStatistics(points []SmokeHistoryPoint, value func(SmokeHistoryPoint) float64) smokeIntervalStats {
	stats := smokeIntervalStats{Minimum: math.Inf(1)}
	for _, point := range points {
		v := value(point)
		if !math.IsNaN(v) {
			stats.Count++
			stats.Minimum = math.Min(stats.Minimum, v)
			stats.Maximum = math.Max(stats.Maximum, v)
		}
	}
	if stats.Count == 0 {
		return stats
	}
	scale := stats.Maximum
	if scale == 0 {
		scale = 1
	}
	// Normalize before accumulating variance so valid large values cannot overflow.
	mean, square, count := 0.0, 0.0, 0
	for _, point := range points {
		v := value(point)
		if math.IsNaN(v) {
			continue
		}
		count++
		delta := v/scale - mean
		mean += delta / float64(count)
		square += delta * (v/scale - mean)
	}
	stats.Average = mean * scale
	stats.Deviation = math.Sqrt(math.Max(square/float64(count), 0)) * scale
	return stats
}

func (summary *smokeHistorySummary) setScale(maximum float64) {
	summary.Floor = 0
	summary.Scale = maximum
	summary.Maximum = formatSmokeValue(maximum, 2)
	summary.HalfMaximum = formatSmokeValue(maximum/2, 2)
	for i := range summary.Axis {
		summary.Axis[i] = strconv.FormatFloat(maximum*(float64(4-i)/4), 'g', 4, 64)
	}
}

func (summary *smokeHistorySummary) setLogScale(maximum float64) {
	minimum, maximum := smokeLogBounds(maximum)
	summary.Scale, summary.Floor = maximum, minimum
	summary.Maximum = formatSmokeValue(maximum, 2)
	low, span := smokeLog(minimum), smokeLog(maximum)-smokeLog(minimum)
	for i := range summary.Axis {
		value := smokeExp(low + span*float64(4-i)/4)
		if i == 0 {
			value = maximum
		} else if i == 4 {
			value = minimum
		}
		summary.Axis[i] = strconv.FormatFloat(value, 'g', 4, 64)
	}
}

func smokeMedianLines(columns []smokeColumn) []string {
	var lines, segment []string
	flush := func() {
		if len(segment) > 1 {
			lines = append(lines, strings.Join(segment, " "))
		}
		segment = nil
	}
	for _, column := range columns {
		if !column.HasMedian {
			flush()
			continue
		}
		segment = append(segment, column.X+","+column.Median)
	}
	flush()
	return lines
}

func (d *Dashboard) renderSmokeHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	source, host := r.URL.Query().Get("source"), r.URL.Query().Get("host")
	hierarchy := r.URL.Query().Get("hierarchy")
	navigation, validHierarchy := d.navigation(hierarchy, source, "targets", "")
	if !validHierarchy {
		hierarchy = ""
		navigation, _ = d.navigation("", source, "targets", "")
	}
	span := r.URL.Query().Get("range")
	compare, embedded := r.URL.Query().Get("compare"), r.URL.Query().Get("embedded")
	if (compare != "" && compare != "1") || (embedded != "" && embedded != "1") || (compare != "" && embedded != "") {
		http.Error(w, "unsupported history view", http.StatusBadRequest)
		return
	}
	d.mu.RLock()
	ranges := append([]SmokeHistoryRange(nil), d.smokeRanges...)
	width, height := d.smokeWidth, d.smokeHeight
	tolerance := d.unisonTolerance
	captionFormat := d.detailTimeFormat
	noDataColor := d.detailNoDataColor
	lossBackground := d.detailLossBackground
	lossColors := append([]smokeping.DetailLossColor(nil), d.detailLossColors...)
	uptimeColors := append([]smokeping.DetailUptimeColor(nil), d.detailUptimeColors...)
	graphColors := d.smokeGraphColors
	maxRTT := d.detailMaxRTT
	logarithmic := d.detailLogarithmic
	allowed, fetch := d.smokeSources[source], d.smokeHistory
	if d.smokeDetailHistory != nil {
		fetch = d.smokeDetailHistory
	}
	history := d.targets[targetKey{source: source, host: host}]
	remote, isRemote := d.remoteSmoke[targetKey{source: source, host: host}]
	targetName := d.labels[targetKey{source: source, host: host}].FriendlyName
	if targetName == "" && isRemote {
		targetName = d.labels[targetKey{source: remote.LocalSource, host: host}].FriendlyName
	}
	if targetName == "" {
		targetName = d.labels[targetKey{source: source, host: host}].Name
	}
	if targetName == "" {
		targetName = host
	}
	configuredHost := d.smokeHosts[source]
	var raw json.RawMessage
	if len(history) > 0 {
		raw = history[len(history)-1].raw
	}
	d.mu.RUnlock()
	if len(ranges) == 0 {
		ranges = []SmokeHistoryRange{{"1h", "1h"}, {"1d", "1d"}, {"7d", "7d"}}
	}
	if span == "" {
		span = ranges[0].Range
	}
	validRange := false
	for _, graph := range ranges {
		validRange = validRange || graph.Range == span
	}
	if !validRange {
		http.Error(w, "unsupported history range", http.StatusBadRequest)
		return
	}
	duration, err := smokeping.ParseDetailRange(span)
	if err != nil {
		http.Error(w, "invalid configured history range", http.StatusInternalServerError)
		return
	}
	seconds := int64(duration / time.Second)
	zoom := r.URL.Query().Get("zoom")
	const maxZoomSeconds = int64(10 * 365 * 86400)
	if zoom != "" {
		seconds, err = strconv.ParseInt(zoom, 10, 64)
		if err != nil || seconds < 1 || seconds > maxZoomSeconds || compare != "" || embedded != "" {
			http.Error(w, "invalid history zoom", http.StatusBadRequest)
			return
		}
		zoom = strconv.FormatInt(seconds, 10)
	}
	now := time.Now().Unix()
	end := now
	var anchored bool
	if text := r.URL.Query().Get("until"); text != "" {
		end, err = strconv.ParseInt(text, 10, 64)
		if err != nil || end <= seconds || end > now {
			http.Error(w, "invalid history end time", http.StatusBadRequest)
			return
		}
		anchored = true
	}
	var anchor string
	if anchored {
		anchor = strconv.FormatInt(end, 10)
	}
	configuredTarget := configuredHost != "" && configuredHost == host
	if !allowed || (raw == nil && !isRemote && !configuredTarget) || fetch == nil {
		http.NotFound(w, r)
		return
	}
	if compare == "1" {
		w.Header().Add("Vary", "HX-Request")
		if anchor == "" {
			anchor = strconv.FormatInt(end, 10)
		}
		view := struct {
			Source, Host, Sender, Selected, Anchor, Hierarchy string
			Nav                                               navigationView
			Ranges                                            []SmokeHistoryRange
			UnisonTolerance                                   float64
		}{Source: source, Host: host, Sender: remote.Sender, Selected: span, Anchor: anchor, Hierarchy: hierarchy, Nav: navigation, Ranges: ranges, UnisonTolerance: tolerance}
		name := "smoke-compare-page.html"
		if r.Header.Get("HX-Request") == "true" {
			name = "smoke-compare.html"
		}
		var body bytes.Buffer
		if err := templates.ExecuteTemplate(&body, name, view); err != nil {
			logging.Printf("vodka", "ERROR", "render smoke comparison: %v", err)
			http.Error(w, "failed to render historical data", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(body.Bytes())
		return
	}
	var label string
	if embedded == "1" {
		index, err := strconv.Atoi(r.URL.Query().Get("index"))
		if err != nil || index < 0 || index >= len(ranges) || ranges[index].Range != span {
			http.Error(w, "invalid history range index", http.StatusBadRequest)
			return
		}
		label = ranges[index].Label
	}
	row := map[string]any{"host": host}
	if raw != nil && !isRemote {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&row); err != nil {
			logging.Printf("vodka", "ERROR", "smoke history %q %q: invalid stored row: %v", source, host, err)
			http.Error(w, "historical data unavailable", http.StatusBadGateway)
			return
		}
	}
	fetchEnd := int64(0)
	if anchored {
		fetchEnd = end
	}
	fetchSpan := "-" + span
	if zoom != "" {
		fetchSpan = "-" + zoom + "s"
	}
	series, err := fetch(r.Context(), source, host, fetchSpan, fetchEnd, row)
	if err != nil {
		logging.Printf("vodka", "ERROR", "smoke history %q %q: %v", source, host, err)
		http.Error(w, "historical data unavailable", http.StatusBadGateway)
		return
	}
	columns, valid := smokeHistoryChartWithScale(series.Points, maxRTT*1000, logarithmic)
	if !valid || series.Step <= 0 || series.Until < series.From {
		http.Error(w, "invalid historical data", http.StatusBadGateway)
		return
	}
	var customLossColors []smokeLossColor
	if len(lossColors) > 0 && len(series.Points) > 0 {
		pings := len(series.Points[0].Pings)
		customLossColors = smokeCustomLossColors(lossColors, pings)
		for i, point := range series.Points {
			color := smokeCustomLossColor(customLossColors, point.Loss, pings)
			columns[i].MedianColor = color.Median
			columns[i].LossPalette = color.Palette
			if lossBackground {
				columns[i].LossBackground = color.background
			}
		}
	} else if lossBackground && len(series.Points) > 0 {
		scale := newLossBackgroundScale(len(series.Points[0].Pings))
		for i, point := range series.Points {
			columns[i].LossBackground = scale.color(point.Loss)
		}
	}
	var uptimeLegend []smokeUptimeColor
	if series.UptimeAvailable && !lossBackground {
		uptimeLegend = smokeUptimeColors(uptimeColors)
		for i, point := range series.Points {
			if math.IsInf(point.Uptime, 0) || point.Uptime < 0 {
				http.Error(w, "invalid historical uptime", http.StatusBadGateway)
				return
			}
			columns[i].UptimeBackground = smokeUptimeColorFor(uptimeLegend, point.Uptime)
			for _, entry := range uptimeLegend {
				if entry.Color == columns[i].UptimeBackground {
					columns[i].UptimePalette = entry.Palette
					break
				}
			}
		}
	}
	inspection, valid := inspectSmokeHistory(series, columns)
	if !valid {
		http.Error(w, "invalid historical timestamps", http.StatusBadGateway)
		return
	}
	ticks, valid := smokeTimeTicks(series)
	if !valid {
		http.Error(w, "invalid historical timestamps", http.StatusBadGateway)
		return
	}
	summary := summarizeSmokeHistory(series.Points, columns)
	if series.StatisticsPoints != nil {
		stats := summarizeSmokeHistory(series.StatisticsPoints, nil)
		summary.LatestMedian, summary.LatestLoss = stats.LatestMedian, stats.LatestLoss
		summary.AverageMedian, summary.MinimumMedian, summary.MaximumMedian = stats.AverageMedian, stats.MinimumMedian, stats.MaximumMedian
		summary.AverageLoss, summary.MinimumLoss, summary.MaximumLoss = stats.AverageLoss, stats.MinimumLoss, stats.MaximumLoss
		summary.MedianDeviation, summary.MedianDeviationRatio = stats.MedianDeviation, stats.MedianDeviationRatio
		summary.Intervals, summary.MedianIntervals, summary.LossIntervals = stats.Intervals, stats.MedianIntervals, stats.LossIntervals
	}
	type graphRow struct {
		Average, Minimum, Maximum, Last string
	}
	type graphStatistics struct {
		Median, Loss     graphRow
		Deviation, Ratio string
	}
	var nativeStats *graphStatistics
	if stats := series.DetailStats; stats != nil {
		format := func(value float64, unit string) string {
			if math.IsNaN(value) {
				return "—"
			}
			return formatSmokeValue(value, 2) + unit
		}
		nativeStats = &graphStatistics{
			Median:    graphRow{format(stats.MedianAverage, " ms"), format(stats.MedianMinimum, " ms"), format(stats.MedianMaximum, " ms"), format(stats.MedianLast, " ms")},
			Loss:      graphRow{format(stats.LossAverage, "%"), format(stats.LossMinimum, "%"), format(stats.LossMaximum, "%"), format(stats.LossLast, "%")},
			Deviation: "—", Ratio: "—",
		}
		raw := smokeIntervalStatistics(series.StatisticsPoints, func(point SmokeHistoryPoint) float64 { return point.Median })
		if raw.Count > 0 {
			nativeStats.Deviation = format(raw.Deviation, " ms")
			if raw.Deviation > 0 {
				ratio := stats.MedianAverage / raw.Deviation
				if !math.IsNaN(ratio) && !math.IsInf(ratio, 0) {
					nativeStats.Ratio = format(ratio, "")
				}
			}
		}
	}
	view := struct {
		Source, Host, Sender, From, Until, Selected, Label string
		TargetName, FinalInterval                          string
		Anchor, Previous, Next, Zoom, ZoomIn, ZoomOut      string
		Hierarchy                                          string
		Nav                                                navigationView
		Caption                                            string
		GraphColors                                        smokeGraphColors
		NoDataColor                                        string
		Columns                                            []smokeColumn
		Inspection                                         []smokeHistoryInspection
		TimeTicks                                          []smokeTimeTick
		Ranges                                             []SmokeHistoryRange
		Summary                                            smokeHistorySummary
		NativeStats                                        *graphStatistics
		Width, Height                                      int
		Embedded, Anchored, InspectionSampled              bool
		DragZoom                                           bool
		GraphStart, GraphEnd, MaxEnd                       int64
		StatisticsSeparate                                 bool
		LossBackgroundEnabled                              bool
		CustomLossColors                                   bool
		DefaultUptimeColors                                bool
		LossColors                                         []smokeLossColor
		UptimeColors                                       []smokeUptimeColor
		UptimeLast                                         string
		ColoredMedianLines                                 []smokeColoredLine
		LimitScale                                         bool
		Logarithmic                                        bool
	}{
		Source: source, Host: host, Sender: remote.Sender, TargetName: targetName, Selected: span, Label: label, Hierarchy: hierarchy, Nav: navigation, Embedded: embedded == "1", Anchor: anchor, Anchored: anchored, Zoom: zoom, NoDataColor: noDataColor,
		From:    time.Unix(series.From, 0).UTC().Format(time.RFC3339),
		Until:   time.Unix(series.Until, 0).UTC().Format(time.RFC3339),
		Columns: columns, Inspection: inspection, TimeTicks: ticks, Ranges: ranges, Summary: summary, NativeStats: nativeStats, Width: width, Height: height,
		InspectionSampled: len(series.Points) > maxSmokeInspectionPoints, LossBackgroundEnabled: lossBackground,
		StatisticsSeparate: series.StatisticsPoints != nil,
		CustomLossColors:   len(lossColors) > 0, LossColors: customLossColors, ColoredMedianLines: smokeColoredMedianLines(columns),
		UptimeColors: uptimeLegend, DefaultUptimeColors: len(uptimeColors) == 0,
		GraphColors: graphColors,
	}
	finalFrom, finalStep, finalCount := series.From, series.Step, len(series.Points)
	if series.StatisticsPoints != nil {
		finalFrom, finalStep, finalCount = series.StatisticsFrom, series.StatisticsStep, len(series.StatisticsPoints)
	}
	if finalCount > 0 && finalStep > 0 && int64(finalCount) <= math.MaxInt64/finalStep {
		offset := int64(finalCount) * finalStep
		if finalFrom <= math.MaxInt64-offset {
			view.FinalInterval = time.Unix(finalFrom+offset, 0).UTC().Format(time.RFC3339)
		}
	}
	if embedded != "1" && len(series.Points) > 1 {
		view.GraphStart = series.From + series.Step
		view.GraphEnd = series.From + int64(len(series.Points))*series.Step
		view.MaxEnd = now
		view.DragZoom = view.GraphStart > 0 && view.GraphEnd > view.GraphStart && view.GraphStart < now
	}
	if len(uptimeLegend) > 0 && series.DetailStats != nil {
		uptime := series.DetailStats.UptimeLast
		if math.IsInf(uptime, 0) || uptime < 0 {
			http.Error(w, "invalid historical uptime", http.StatusBadGateway)
			return
		}
		if math.IsNaN(uptime) {
			view.UptimeLast = "unknown"
		} else {
			view.UptimeLast = fmt.Sprintf("%.1f days", uptime/86400)
		}
	}
	if maxRTT > 0 && view.Summary.Scale > maxRTT*1000 {
		view.Summary.setScale(maxRTT * 1000)
		view.LimitScale = true
	}
	if logarithmic {
		view.Summary.setLogScale(view.Summary.Scale)
		view.LimitScale, view.Logarithmic = true, true
	}
	if captionFormat != "" {
		view.Caption, err = smokeping.FormatPresentationTime(captionFormat, time.Unix(end, 0).UTC())
		if err != nil {
			logging.Printf("vodka", "ERROR", "invalid detail caption format: %v", err)
			http.Error(w, "invalid configured history caption", http.StatusInternalServerError)
			return
		}
	}
	if end > 2*seconds {
		view.Previous = strconv.FormatInt(end-seconds, 10)
	}
	if anchored && end < now-seconds {
		view.Next = strconv.FormatInt(end+seconds, 10)
	}
	zoomLink := func(width int64) string {
		middle := end - seconds/2
		until := middle + width/2
		if until > now {
			until = now
		}
		if until <= width {
			return ""
		}
		query := url.Values{"source": {source}, "host": {host}, "range": {span},
			"until": {strconv.FormatInt(until, 10)}, "zoom": {strconv.FormatInt(width, 10)}}
		if hierarchy != "" {
			query.Set("hierarchy", hierarchy)
		}
		return "/smoke-history?" + query.Encode()
	}
	if seconds > 1 {
		view.ZoomIn = zoomLink(seconds / 2)
	}
	if seconds <= maxZoomSeconds/2 {
		view.ZoomOut = zoomLink(seconds * 2)
	}
	var body bytes.Buffer
	name := "smoke-history.html"
	w.Header().Add("Vary", "HX-Request")
	if r.Header.Get("HX-Request") != "true" && embedded != "1" {
		name = "smoke-history-page.html"
	}
	if err := templates.ExecuteTemplate(&body, name, view); err != nil {
		logging.Printf("vodka", "ERROR", "render smoke history: %v", err)
		http.Error(w, "failed to render historical data", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(body.Bytes())
}
