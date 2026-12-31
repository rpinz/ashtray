package web

import (
	"math"
	"strconv"
	"strings"
)

// overviewReplyDeviation mirrors the bundled Perl CDEF, which substitutes
// zero for unknown reply slots before calculating population deviation.
func overviewReplyDeviation(pings []float64) float64 {
	if len(pings) == 0 {
		return math.NaN()
	}
	maximum := 0.0
	for _, value := range pings {
		if math.IsNaN(value) {
			continue
		}
		if math.IsInf(value, 0) || value < 0 {
			return math.NaN()
		}
		maximum = math.Max(maximum, value)
	}
	if maximum == 0 {
		return 0
	}
	mean, squared := 0.0, 0.0
	for i, value := range pings {
		if math.IsNaN(value) {
			value = 0
		}
		value /= maximum
		delta := value - mean
		mean += delta / float64(i+1)
		squared += delta * (value - mean)
	}
	return maximum * math.Sqrt(math.Max(0, squared/float64(len(pings))))
}

func smokeOverviewColumns(points []SmokeHistoryPoint) ([]smokeColumn, float64, bool) {
	columns, valid := smokeHistoryChart(points)
	if !valid {
		return nil, 0, false
	}
	maximum := 0.0
	for _, point := range points {
		if !math.IsNaN(point.Median) {
			half := overviewReplyDeviation(point.Pings) / 2
			upper := point.Median + half
			if math.IsInf(upper, 0) {
				upper = math.MaxFloat64
			}
			maximum = math.Max(maximum, upper)
		}
	}
	if maximum == 0 {
		maximum = 1
	}
	y := func(value float64) string {
		return strconv.FormatFloat(90-fraction(value, 0, maximum)*85, 'f', 2, 64)
	}
	for i, point := range points {
		columns[i].Layers = nil
		if math.IsNaN(point.Median) {
			continue
		}
		half := overviewReplyDeviation(point.Pings) / 2
		upper := point.Median + half
		if math.IsInf(upper, 0) {
			upper = math.MaxFloat64
		}
		columns[i].Median = y(point.Median)
		columns[i].Layers = []smokeLayer{{Low: y(math.Max(0, point.Median-half)), High: y(upper)}}
	}
	return columns, maximum, true
}

func smokeOverviewBands(columns []smokeColumn) []string {
	var bands, upper, lower []string
	flush := func() {
		if len(upper) > 1 {
			for i := len(lower) - 1; i >= 0; i-- {
				upper = append(upper, lower[i])
			}
			bands = append(bands, strings.Join(upper, " "))
		}
		upper, lower = nil, nil
	}
	for _, column := range columns {
		if !column.HasMedian || len(column.Layers) != 1 {
			flush()
			continue
		}
		upper = append(upper, column.X+","+column.Layers[0].High)
		lower = append(lower, column.X+","+column.Layers[0].Low)
	}
	flush()
	return bands
}

type smokeOverviewStatistics struct {
	AverageDeviation, MedianDeviationRatio string
}

func overviewDeviationAverage(points []SmokeHistoryPoint) smokeIntervalStats {
	return smokeIntervalStatistics(points, func(point SmokeHistoryPoint) float64 {
		return overviewReplyDeviation(point.Pings)
	})
}

func summarizeOverviewReplies(points []SmokeHistoryPoint, graph *SmokeGraphStatistics) smokeOverviewStatistics {
	result := smokeOverviewStatistics{AverageDeviation: "—", MedianDeviationRatio: "—"}
	deviation := overviewDeviationAverage(points)
	median := smokeIntervalStatistics(points, func(point SmokeHistoryPoint) float64 { return point.Median })
	if graph != nil {
		deviation.Average, deviation.Count = graph.ReplyDeviationAverage, 1
		median.Average, median.Count = graph.MedianAverage, 1
		if math.IsNaN(deviation.Average) {
			deviation.Count = 0
		}
		if math.IsNaN(median.Average) {
			median.Count = 0
		}
	}
	if deviation.Count != 0 {
		result.AverageDeviation = formatSmokeValue(deviation.Average, 2) + " ms"
		if deviation.Average > 0 && median.Count > 0 {
			ratio := median.Average / deviation.Average
			if !math.IsNaN(ratio) && !math.IsInf(ratio, 0) {
				result.MedianDeviationRatio = formatSmokeValue(ratio, 2)
			}
		}
	}
	return result
}
