package rrd

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

// SmokePoint retains RRD-ranked replies, including unknown slots represented by NaN.
type SmokePoint struct {
	Uptime, Loss, Median float64
	Pings                []float64
}

type SmokeHistory struct {
	From, Until, Step int64
	Points            []SmokePoint
	GraphStats        *SmokeGraphStatistics
	DetailStats       *SmokeDetailStatistics
}

var errSingleSmokeSample = errors.New("RRD fetch requires at least two regularly spaced samples")

// GetSmoke reads all ranked data sources in a single RRD fetch.
func (o *SmokeOutput) GetSmoke(ctx context.Context, filename string, from, until int64) (SmokeHistory, error) {
	return o.getSmoke(ctx, filename, from, until, 0, false, false)
}

// GetSmokeForWidth uses RRDtool's graph-width consolidation for an overview.
func (o *SmokeOutput) GetSmokeForWidth(ctx context.Context, filename string, from, until int64, width int) (SmokeHistory, error) {
	if width < 10 || width > 4096 {
		return SmokeHistory{}, errors.New("invalid SmokePing overview width")
	}
	return o.getSmoke(ctx, filename, from, until, width, true, false)
}

// GetSmokeDetailForWidth uses graph-width consolidation and detail graph statistics.
func (o *SmokeOutput) GetSmokeDetailForWidth(ctx context.Context, filename string, from, until int64, width int) (SmokeHistory, error) {
	if width < 10 || width > 4096 {
		return SmokeHistory{}, errors.New("invalid SmokePing detail width")
	}
	return o.getSmoke(ctx, filename, from, until, width, false, true)
}

// GetSmokePlotForWidth reads width-consolidated points without graph statistics.
func (o *SmokeOutput) GetSmokePlotForWidth(ctx context.Context, filename string, from, until int64, width int) (SmokeHistory, error) {
	if width < 10 || width > 4096 {
		return SmokeHistory{}, errors.New("invalid SmokePing plot width")
	}
	return o.getSmoke(ctx, filename, from, until, width, false, false)
}

func (o *SmokeOutput) getSmoke(ctx context.Context, filename string, from, until int64, width int, graphStats, detailStats bool) (SmokeHistory, error) {
	if from >= until {
		return SmokeHistory{}, errors.New("invalid SmokePing history request")
	}
	if !filepath.IsAbs(filename) {
		filename = filepath.Join(o.config.BaseDir, filename)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	info, err := o.info(ctx, filename)
	if err != nil {
		return SmokeHistory{}, err
	}
	if err := validateSmokeInfo(info, o.config.Step, o.config.Pings); err != nil {
		return SmokeHistory{}, fmt.Errorf("RRD %q: %w", filename, err)
	}
	const maxRetrySpan = int64(10 * 365 * 86400)
	for {
		var history SmokeHistory
		if width > 0 {
			history, err = exportSmokeHistory(ctx, o.config.Command, filename, from, until, width, o.config.Pings)
			if err == nil && graphStats {
				history.GraphStats, err = graphSmokeStatistics(ctx, o.config.Command, filename, from, until, width, o.config.Pings)
			} else if err == nil && detailStats {
				history.DetailStats, err = graphSmokeDetailStatistics(ctx, o.config.Command, filename, from, until, width, o.config.Pings)
			}
		} else {
			var data string
			data, err = fetchRRDData(ctx, o.config.Command, filename, from, until)
			if err == nil {
				history, err = parseSmokeHistory(data, o.config.Pings)
			}
		}
		if !errors.Is(err, errSingleSmokeSample) {
			return history, err
		}
		if until < math.MinInt64+maxRetrySpan || from <= until-maxRetrySpan {
			return SmokeHistory{}, err
		}
		span := until - from
		next := span * 2
		if minimum := int64(o.config.Step) * 2; next < minimum {
			next = minimum
		}
		if next > maxRetrySpan {
			next = maxRetrySpan
		}
		from = until - next
	}
}

func parseSmokeHistory(data string, pings int) (SmokeHistory, error) {
	lines := strings.Split(strings.TrimSpace(data), "\n")
	if len(lines) < 2 {
		return SmokeHistory{}, errors.New("RRD fetch requires at least two samples")
	}
	names := strings.Fields(lines[0])
	expected := smokeNames(pings)
	if len(names) != len(expected) {
		return SmokeHistory{}, errors.New("invalid SmokePing RRD data sources")
	}
	for i := range names {
		if names[i] != expected[i] {
			return SmokeHistory{}, errors.New("invalid SmokePing RRD data source order")
		}
	}
	var result SmokeHistory
	var first, previous int64
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		stamp, raw, ok := strings.Cut(line, ":")
		timestamp, err := strconv.ParseInt(strings.TrimSpace(stamp), 10, 64)
		values := strings.Fields(raw)
		if !ok || err != nil || len(values) != len(names) {
			return SmokeHistory{}, fmt.Errorf("invalid RRD fetch row %q", line)
		}
		parsed := make([]float64, len(values))
		for i, value := range values {
			switch strings.ToLower(value) {
			case "nan", "+nan", "-nan":
				parsed[i] = math.NaN()
			default:
				parsed[i], err = strconv.ParseFloat(value, 64)
				if err != nil || math.IsInf(parsed[i], 0) || parsed[i] < 0 {
					return SmokeHistory{}, fmt.Errorf("invalid RRD value %q", value)
				}
			}
		}
		if !math.IsNaN(parsed[1]) && parsed[1] > float64(pings) {
			return SmokeHistory{}, errors.New("invalid SmokePing RRD loss")
		}
		switch len(result.Points) {
		case 0:
			first = timestamp
		case 1:
			if timestamp <= previous || (previous < 0 && timestamp > math.MaxInt64+previous) {
				return SmokeHistory{}, errors.New("invalid RRD fetch step")
			}
			result.Step = timestamp - previous
		default:
			if previous > math.MaxInt64-result.Step || timestamp != previous+result.Step {
				return SmokeHistory{}, errors.New("irregular RRD fetch timestamps")
			}
		}
		previous = timestamp
		point := SmokePoint{Uptime: parsed[0], Loss: parsed[1] / float64(pings), Median: parsed[2] * 1000, Pings: parsed[3:]}
		if math.IsInf(point.Median, 0) {
			return SmokeHistory{}, errors.New("RRD median overflow")
		}
		for i := range point.Pings {
			point.Pings[i] *= 1000
			if math.IsInf(point.Pings[i], 0) {
				return SmokeHistory{}, errors.New("RRD ping overflow")
			}
		}
		result.Points = append(result.Points, point)
	}
	if len(result.Points) == 1 {
		return SmokeHistory{}, errSingleSmokeSample
	}
	if len(result.Points) == 0 || first < math.MinInt64+result.Step {
		return SmokeHistory{}, errors.New("RRD fetch requires at least two regularly spaced samples")
	}
	result.From, result.Until = first-result.Step, previous
	return result, nil
}
