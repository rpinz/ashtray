package web

import (
	"math"
	"sort"
)

type lossBackgroundThreshold struct {
	count int
	color string
}

type lossBackgroundScale struct {
	pings      int
	thresholds []lossBackgroundThreshold
}

func newLossBackgroundScale(pings int) lossBackgroundScale {
	scale := lossBackgroundScale{pings: pings}
	if pings < 1 {
		return scale
	}
	colors := map[int]string{}
	colors[max(pings/100, 1)] = "#a9e7ff"
	colors[max(pings*5/100, 2)] = "#a9c7ff"
	colors[max(pings*10/100, 3)] = "#d3a9ff"
	colors[max(pings*25/100, 4)] = "#ffa9fe"
	colors[max(pings*50/100, 5)] = "#ffc6a9"
	colors[pings-1] = "#ffa9a9"
	colors[pings] = "#ff8a8a"
	thresholds := make([]int, 0, len(colors))
	for threshold := range colors {
		if threshold > 0 && threshold <= pings {
			thresholds = append(thresholds, threshold)
		}
	}
	sort.Ints(thresholds)
	for _, threshold := range thresholds {
		scale.thresholds = append(scale.thresholds, lossBackgroundThreshold{count: threshold, color: colors[threshold]})
	}
	return scale
}

func (scale lossBackgroundScale) color(loss float64) string {
	if math.IsNaN(loss) || loss <= 0 || scale.pings < 1 {
		return ""
	}
	count := math.Nextafter(loss*float64(scale.pings), math.Inf(-1))
	for _, threshold := range scale.thresholds {
		if count <= float64(threshold.count) {
			return threshold.color
		}
	}
	return ""
}
