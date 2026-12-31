package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
)

type legacySmokeLayer struct {
	Y, Height, Opacity string
}

type legacySmokeBar struct {
	X, Width, Y, Color string
	Layers             []legacySmokeLayer
}

type legacySmokestack struct {
	Host string
	Axes graphAxes
	Bars []legacySmokeBar
}

func legacyLossColor(loss float64) string {
	switch {
	case loss == 0:
		return "lime"
	case loss <= .2:
		return "aqua"
	case loss <= .3:
		return "blue"
	case loss <= .4:
		return "darkslateblue"
	case loss <= .5:
		return "purple"
	case loss <= .9:
		return "magenta"
	default:
		return "red"
	}
}

func makeLegacySmokestack(histories map[string][]sample, selected map[string]bool) (legacySmokestack, error) {
	var chart legacySmokestack
	for host := range histories {
		if (selected == nil || selected[host]) && (chart.Host == "" || host < chart.Host) {
			chart.Host = host
		}
	}
	chart.Axes.Label = "Latency (ms)"
	history := append([]sample(nil), histories[chart.Host]...)
	if len(history) > 150 {
		history = history[len(history)-150:]
	}
	sort.SliceStable(history, func(i, j int) bool { return history[i].ts < history[j].ts })
	if len(history) == 0 {
		chart.Axes.Values = graphValueTicks(0, 1, "", false)
		chart.Axes.TimeNotice = "Time unavailable"
		return chart, nil
	}
	minimum, maximum := math.Inf(1), math.Inf(-1)
	for _, point := range history {
		if point.hasLatency {
			minimum = math.Min(minimum, point.min)
			maximum = math.Max(maximum, point.max)
		}
	}
	hasValues := !math.IsInf(minimum, 1)
	if !hasValues {
		minimum, maximum = 0, 1
	} else if maximum <= math.MaxFloat64/1.25 {
		maximum *= 1.25
	} else {
		maximum = math.MaxFloat64
	}
	if minimum == maximum {
		if maximum == math.MaxFloat64 {
			minimum = maximum / 2
		} else {
			maximum = minimum + math.Max(1, math.Abs(minimum)*.01)
		}
	}
	chart.Axes.Values = graphValueTicks(minimum, maximum, "", hasValues)
	chart.Axes.Times, chart.Axes.TimeNotice = graphTimeTicks(history[0].ts, history[len(history)-1].ts, true)
	format := func(value float64) string { return strconv.FormatFloat(value, 'f', 2, 64) }
	width := 300 / float64(len(history))
	y := func(value float64) float64 { return 95 - fraction(value, minimum, maximum)*90 }
	for _, point := range history {
		var row struct {
			Host string        `json:"host"`
			Loss *float64      `json:"loss"`
			Data []json.Number `json:"data"`
		}
		if err := json.Unmarshal(point.raw, &row); err != nil {
			return legacySmokestack{}, fmt.Errorf("decode replies for %q: %w", chart.Host, err)
		}
		if row.Host != chart.Host || row.Loss == nil {
			return legacySmokestack{}, errors.New("source does not contain target latency samples")
		}
		if !point.hasLatency {
			continue
		}
		type frequency struct {
			value float64
			count int
		}
		var values []frequency
		index := make(map[float64]int)
		for _, raw := range row.Data {
			value, err := raw.Float64()
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < point.min || value > point.max {
				return legacySmokestack{}, errors.New("reply is outside its latency range")
			}
			if i, ok := index[value]; ok {
				values[i].count++
			} else {
				index[value] = len(values)
				values = append(values, frequency{value: value, count: 1})
			}
		}
		x := 150.0
		if history[0].ts != history[len(history)-1].ts {
			x = fraction(point.ts, history[0].ts, history[len(history)-1].ts) * 300
		}
		bar := legacySmokeBar{X: format(x - width/2), Width: format(width), Y: format(y(point.avg) - 2), Color: legacyLossColor(point.loss)}
		for _, value := range values {
			bar.Layers = append(bar.Layers, legacySmokeLayer{
				Y: format(y(value.value)), Height: format(y(point.min) - y(value.value)),
				Opacity: strconv.FormatFloat(float64(value.count)/float64(len(row.Data)), 'f', 4, 64),
			})
		}
		chart.Bars = append(chart.Bars, bar)
	}
	return chart, nil
}
