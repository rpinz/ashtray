package web

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
)

type smokeLayer struct {
	Low, High string
}

type smokeColumn struct {
	X, Median, LossX, LossHeight                        string
	LossPlotX, LossPlotWidth, LossPlotY, LossPlotHeight string
	LossBackground                                      string
	UptimeBackground                                    string
	MedianColor                                         string
	LossPalette, UptimePalette                          int
	Layers                                              []smokeLayer
	HasMedian, HasLoss                                  bool
}

// smokeChart pairs ranked replies from the outside inward, retaining loss as
// unknown slots rather than treating missing replies as zero-latency samples.
func smokeChart(history []sample) []smokeColumn {
	return smokeChartLimited(history, 0)
}

func smokeChartLimited(history []sample, maxRTT float64) []smokeColumn {
	maximum := 0.0
	for _, s := range history {
		if value, ok := groupValue(s, "", "median"); maxRTT > 0 && ok && value > maxRTT {
			continue
		}
		maximum = math.Max(maximum, s.max)
	}
	if maximum == 0 {
		maximum = 1
	}
	format := func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }
	y := func(v float64) string { return format(90 - fraction(v, 0, maximum)*85) }
	var columns []smokeColumn
	for i, s := range history {
		var row struct {
			Count       json.Number   `json:"cnt"`
			Data        []json.Number `json:"data"`
			Median      *json.Number  `json:"median"`
			SmokeRemote bool          `json:"smoke_remote"`
		}
		if err := json.Unmarshal(s.raw, &row); err != nil {
			continue
		}
		count, err := row.Count.Int64()
		if err != nil || count < 0 || count < int64(len(row.Data)) {
			continue
		}
		median, hasMedian := groupValue(s, "", "median")
		excluded := maxRTT > 0 && hasMedian && median > maxRTT
		values := make([]float64, 0, len(row.Data))
		valid := true
		for _, raw := range row.Data {
			v, err := raw.Float64()
			if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) || (v > maximum && !excluded) {
				valid = false
				break
			}
			values = append(values, v)
		}
		if !valid || row.Data == nil {
			continue
		}
		sort.Float64s(values)
		x := 0.0
		if len(history) > 1 {
			x = float64(i) * 300 / float64(len(history)-1)
		}
		column := smokeColumn{X: format(x), LossX: format(math.Max(0, math.Min(298, x-1))), LossHeight: format(s.loss * 8), HasLoss: true}
		if excluded {
			columns = append(columns, column)
			continue
		}
		if row.SmokeRemote && row.Median != nil {
			median, err := row.Median.Float64()
			if err != nil || math.IsNaN(median) || math.IsInf(median, 0) || median < 0 || median > maximum {
				continue
			}
			column.HasMedian = true
			column.Median = y(median)
		} else if !row.SmokeRemote && len(values) > 0 {
			column.HasMedian = true
			column.Median = y(values[len(values)/2])
		}
		if count >= 3 {
			padding := (count - int64(len(values))) / 2
			for index := range values {
				low := padding + int64(index)
				high := count - 1 - low
				if low >= high {
					break
				}
				opposite := high - padding
				if opposite >= 0 && opposite < int64(len(values)) {
					column.Layers = append(column.Layers, smokeLayer{Low: y(values[index]), High: y(values[opposite])})
				}
			}
		}
		columns = append(columns, column)
	}
	return columns
}
