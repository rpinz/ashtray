package rrd

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

type SmokeGraphStatistics struct {
	MedianAverage, ReplyDeviationAverage float64
}

type SmokeDetailStatistics struct {
	MedianAverage, MedianMinimum, MedianMaximum, MedianLast float64
	LossAverage, LossMinimum, LossMaximum, LossLast         float64
	UptimeLast                                              float64
}

func graphSmokeDetailStatistics(ctx context.Context, command, filename string, from, until int64, width, pings int) (*SmokeDetailStatistics, error) {
	escaped := strings.ReplaceAll(filename, `:`, `\:`)
	args := []string{"graph", "/dev/null", "--imgformat", "SVG", "--start", strconv.FormatInt(from, 10),
		"--end", strconv.FormatInt(until, 10), "--width", strconv.Itoa(width), "--height", "10",
		"DEF:median=" + escaped + ":median:AVERAGE", "DEF:loss=" + escaped + ":loss:AVERAGE",
		"DEF:uptime=" + escaped + ":uptime:AVERAGE",
		"CDEF:ploss=loss," + strconv.Itoa(pings) + ",/,100,*"}
	for _, field := range []string{"median", "ploss"} {
		for _, function := range []string{"AVERAGE", "MIN", "MAX", "LAST"} {
			args = append(args, "PRINT:"+field+":"+function+":%0.17le")
		}
	}
	args = append(args, "PRINT:uptime:LAST:%0.17le")
	output, err := readRRDCommand(ctx, command, args...)
	if err != nil {
		return nil, err
	}
	lines := strings.Fields(output)
	if len(lines) != 10 || !strings.Contains(lines[0], "x") {
		return nil, errors.New("invalid RRD detail graph statistics")
	}
	values := make([]float64, 9)
	for i, raw := range lines[1:] {
		switch strings.ToLower(raw) {
		case "nan", "+nan", "-nan":
			values[i] = math.NaN()
		default:
			values[i], err = strconv.ParseFloat(raw, 64)
		}
		if err != nil || math.IsInf(values[i], 0) || values[i] < 0 || (i >= 4 && i < 8 && values[i] > 100) {
			return nil, fmt.Errorf("invalid RRD detail graph statistic %q", raw)
		}
		if i < 4 {
			values[i] *= 1000
			if math.IsInf(values[i], 0) {
				return nil, errors.New("RRD detail graph statistic overflow")
			}
		}
	}
	return &SmokeDetailStatistics{
		MedianAverage: values[0], MedianMinimum: values[1], MedianMaximum: values[2], MedianLast: values[3],
		LossAverage: values[4], LossMinimum: values[5], LossMaximum: values[6], LossLast: values[7],
		UptimeLast: values[8],
	}, nil
}

func graphSmokeStatistics(ctx context.Context, command, filename string, from, until int64, width, pings int) (*SmokeGraphStatistics, error) {
	escaped := strings.ReplaceAll(filename, `:`, `\:`)
	args := []string{"graph", "/dev/null", "--imgformat", "SVG", "--start", strconv.FormatInt(from, 10),
		"--end", strconv.FormatInt(until, 10), "--width", strconv.Itoa(width), "--height", "10",
		"DEF:median=" + escaped + ":median:AVERAGE"}
	var sum, square []string
	for i := 1; i <= pings; i++ {
		name := "p" + strconv.Itoa(i)
		raw := "raw" + strconv.Itoa(i)
		args = append(args, "DEF:"+raw+"="+escaped+":ping"+strconv.Itoa(i)+":AVERAGE",
			"CDEF:"+name+"="+raw+",UN,0,"+raw+",IF")
		sum = append(sum, name)
		square = append(square, name+",mean,-,DUP,*")
	}
	args = append(args, "CDEF:mean="+strings.Join(sum, ",")+strings.Repeat(",+", pings-1)+","+strconv.Itoa(pings)+",/",
		"CDEF:deviation="+strings.Join(square, ",")+strings.Repeat(",+", pings-1)+","+strconv.Itoa(pings)+",/,SQRT",
		"VDEF:avgdev=deviation,AVERAGE",
		"PRINT:median:AVERAGE:%0.17le", "PRINT:avgdev:%0.17le")
	output, err := readRRDCommand(ctx, command, args...)
	if err != nil {
		return nil, err
	}
	lines := strings.Fields(output)
	if len(lines) != 3 || !strings.Contains(lines[0], "x") {
		return nil, errors.New("invalid RRD graph statistics")
	}
	values := make([]float64, 2)
	for i, raw := range lines[1:] {
		switch strings.ToLower(raw) {
		case "nan", "+nan", "-nan":
			values[i] = math.NaN()
			err = nil
		default:
			values[i], err = strconv.ParseFloat(raw, 64)
		}
		if err != nil || math.IsInf(values[i], 0) || values[i] < 0 {
			return nil, fmt.Errorf("invalid RRD graph statistic %q", raw)
		}
	}
	for i := range values {
		values[i] *= 1000
		if math.IsInf(values[i], 0) {
			return nil, errors.New("RRD graph statistic overflow")
		}
	}
	return &SmokeGraphStatistics{MedianAverage: values[0], ReplyDeviationAverage: values[1]}, nil
}

func exportSmokeHistory(ctx context.Context, command, filename string, from, until int64, width, pings int) (SmokeHistory, error) {
	names := smokeNames(pings)
	args := []string{"xport", "--start", strconv.FormatInt(from, 10), "--end", strconv.FormatInt(until, 10),
		"--maxrows", strconv.Itoa(width), "--showtime"}
	escaped := strings.ReplaceAll(filename, `:`, `\:`)
	for i, name := range names {
		id := "v" + strconv.Itoa(i)
		args = append(args, "DEF:"+id+"="+escaped+":"+name+":AVERAGE", "XPORT:"+id+":"+name)
	}
	data, err := readRRDCommand(ctx, command, args...)
	if err != nil {
		return SmokeHistory{}, err
	}
	var result struct {
		XMLName xml.Name `xml:"xport"`
		Meta    struct {
			Start   int64    `xml:"start"`
			End     int64    `xml:"end"`
			Step    int64    `xml:"step"`
			Rows    int      `xml:"rows"`
			Columns int      `xml:"columns"`
			Legend  []string `xml:"legend>entry"`
		} `xml:"meta"`
		Rows []struct {
			Time   int64    `xml:"t"`
			Values []string `xml:"v"`
		} `xml:"data>row"`
	}
	decoder := xml.NewDecoder(strings.NewReader(data))
	decoder.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) {
		if !strings.EqualFold(charset, "ISO-8859-1") {
			return nil, fmt.Errorf("unsupported RRD export charset %q", charset)
		}
		return input, nil
	}
	if err := decoder.Decode(&result); err != nil {
		return SmokeHistory{}, fmt.Errorf("invalid RRD export: %w", err)
	}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return SmokeHistory{}, fmt.Errorf("invalid RRD export: %w", err)
		}
		if text, ok := token.(xml.CharData); !ok || strings.TrimSpace(string(text)) != "" {
			return SmokeHistory{}, errors.New("invalid RRD export: trailing XML")
		}
	}
	if result.Meta.Step <= 0 || result.Meta.Rows != len(result.Rows) || result.Meta.Columns != len(names) ||
		len(result.Meta.Legend) != len(names) {
		return SmokeHistory{}, errors.New("invalid RRD export metadata")
	}
	for i, name := range names {
		if result.Meta.Legend[i] != name {
			return SmokeHistory{}, errors.New("invalid RRD export data sources")
		}
	}
	var text strings.Builder
	text.WriteString(strings.Join(names, " "))
	text.WriteByte('\n')
	for i, row := range result.Rows {
		if len(row.Values) != len(names) || (i == 0 && row.Time != result.Meta.Start) ||
			(i == len(result.Rows)-1 && row.Time != result.Meta.End) {
			return SmokeHistory{}, errors.New("invalid RRD export row")
		}
		fmt.Fprintf(&text, "%d: %s\n", row.Time, strings.Join(row.Values, " "))
	}
	history, err := parseSmokeHistory(text.String(), pings)
	if err == nil && history.Step != result.Meta.Step {
		return SmokeHistory{}, errors.New("invalid RRD export step")
	}
	return history, err
}
