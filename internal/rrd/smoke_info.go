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

// SmokeInfoStatistics contains SmokeInfo's median seconds and loss fractions.
type SmokeInfoStatistics struct {
	MedianAverage, MedianMinimum, MedianMaximum, MedianLast float64
	LossAverage, LossMaximum, LossLast                      float64
}

// GetSmokeInfoStatistics reads graph-boundary statistics from the configured RRAs.
func GetSmokeInfoStatistics(ctx context.Context, command, filename, start, end string, pings int) (SmokeInfoStatistics, error) {
	if command == "" || !filepath.IsAbs(filename) || start == "" || end == "" ||
		len(start) > 256 || len(end) > 256 || strings.ContainsAny(start+end, "\x00\r\n") || pings < 1 || pings > 1000 {
		return SmokeInfoStatistics{}, errors.New("invalid SmokeInfo request")
	}
	path := strings.ReplaceAll(filename, `:`, `\:`)
	args := []string{"graph", "/dev/null", "--start", start, "--end", end,
		"DEF:loss_avg_r=" + path + ":loss:AVERAGE", "CDEF:loss_avg=loss_avg_r," + strconv.Itoa(pings) + ",/",
		"VDEF:loss_avg_tot=loss_avg,AVERAGE", "PRINT:loss_avg_tot:%.8le",
		"DEF:loss_max_r=" + path + ":loss:MAX", "CDEF:loss_max=loss_max_r," + strconv.Itoa(pings) + ",/",
		"VDEF:loss_max_tot=loss_max,MAXIMUM", "PRINT:loss_max_tot:%.8le",
		"VDEF:loss_now=loss_avg,LAST", "PRINT:loss_now:%.8le",
		"DEF:median_avg=" + path + ":median:AVERAGE", "VDEF:median_avg_tot=median_avg,AVERAGE", "PRINT:median_avg_tot:%.8le",
		"DEF:median_min=" + path + ":median:MIN", "VDEF:median_min_tot=median_min,MINIMUM", "PRINT:median_min_tot:%.8le",
		"DEF:median_max=" + path + ":median:MAX", "VDEF:median_max_tot=median_max,MAXIMUM", "PRINT:median_max_tot:%.8le",
		"VDEF:median_now=median_avg,LAST", "PRINT:median_now:%.8le"}
	output, err := readRRDCommand(ctx, command, args...)
	if err != nil {
		return SmokeInfoStatistics{}, err
	}
	fields := strings.Fields(output)
	if len(fields) != 8 || !strings.Contains(fields[0], "x") {
		return SmokeInfoStatistics{}, errors.New("invalid SmokeInfo graph output")
	}
	var values [7]float64
	for i, field := range fields[1:] {
		switch strings.ToLower(field) {
		case "nan", "+nan", "-nan":
			values[i] = math.NaN()
		default:
			values[i], err = strconv.ParseFloat(field, 64)
			if err != nil || math.IsInf(values[i], 0) || values[i] < 0 || (i < 3 && values[i] > 1) {
				return SmokeInfoStatistics{}, fmt.Errorf("invalid SmokeInfo statistic %q", field)
			}
		}
	}
	return SmokeInfoStatistics{MedianAverage: values[3], MedianMinimum: values[4], MedianMaximum: values[5], MedianLast: values[6],
		LossAverage: values[0], LossMaximum: values[1], LossLast: values[2]}, nil
}
