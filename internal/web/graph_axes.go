package web

import (
	"math"
	"strconv"
	"strings"
	"time"
)

type graphAxes struct {
	Label, TimeNotice string
	Values            [5]string
	Times             []smokeTimeTick
}

func graphValueLabel(field string, metric bool) string {
	if metric {
		if field == "" {
			return "Value"
		}
		return field
	}
	switch field {
	case "", "avg", "min", "max", "median", "last":
		return "Latency (ms)"
	case "loss":
		return "Packet loss (fraction)"
	case "cnt":
		return "Reply count"
	default:
		return field
	}
}

func graphFormattedLabel(label, format string) string {
	parts := strings.Fields(format)
	if label == "Packet loss (fraction)" && len(parts) > 0 && parts[0] == "pcnt" {
		return "Packet loss (%)"
	}
	return label
}

func graphValueTicks(minimum, maximum float64, format string, hasValues bool) [5]string {
	var ticks [5]string
	for i := range ticks {
		if !hasValues {
			ticks[i] = "—"
			continue
		}
		weight := float64(4-i) / 4
		value := maximum*weight + minimum*(1-weight)
		if format != "" {
			parts := strings.Fields(format)
			if len(parts) > 0 && parts[0] == "pcnt" && math.Abs(value) > math.MaxFloat64/100 {
				ticks[i] = strconv.FormatFloat(value, 'g', 4, 64) + " × 100%"
				if len(parts) == 2 {
					ticks[i] += parts[1]
				}
			} else {
				ticks[i] = formatGraphValue(value, format)
			}
		} else {
			ticks[i] = strconv.FormatFloat(value, 'g', 4, 64)
		}
	}
	return ticks
}

func graphTimeTicks(first, last float64, hasTime bool) ([]smokeTimeTick, string) {
	// Keep timestamps in the range representable by HTML's four-digit years.
	if !hasTime || math.IsNaN(first) || math.IsNaN(last) || math.IsInf(first, 0) || math.IsInf(last, 0) ||
		first < -62135596800 || last > 253402300799 || last < first {
		return nil, "Time unavailable"
	}
	n := 5
	if first == last {
		n = 1
	}
	ticks := make([]smokeTimeTick, 0, n)
	for i := 0; i < n; i++ {
		position := 0.0
		if n > 1 {
			position = float64(i) / float64(n-1)
		}
		stamp := first*(1-position) + last*position
		seconds, fraction := math.Modf(stamp)
		t := time.Unix(int64(seconds), int64(fraction*1e9)).UTC()
		tick := makeSmokeTimeTick(t, position, i == 0, i == n-1 && n > 1)
		if t.Nanosecond() != 0 {
			layout := "15:04:05.000"
			if first != last && last-first < .004 {
				layout = "15:04:05.000000"
			}
			if first != last && last-first < .000004 {
				layout = "15:04:05.000000000"
			}
			tick.Time = t.Format(layout)
			tick.Timestamp = t.Format(time.RFC3339Nano)
		}
		ticks = append(ticks, tick)
	}
	return ticks, ""
}

func graphSampleBounds(history []sample) (float64, float64, bool) {
	minimum, maximum, hasValues := 0.0, 0.0, false
	for _, s := range history {
		if !s.hasLatency {
			continue
		}
		hasValues = true
		minimum, maximum = math.Min(minimum, s.min), math.Max(maximum, s.max)
	}
	if minimum == maximum {
		maximum = minimum + 1
	}
	return minimum, maximum, hasValues
}
