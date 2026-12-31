package web

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/rpinz/ashtray/internal/smokeping"
)

type smokeLossColor struct {
	threshold  float64
	Median     string
	background string
	Label      string
	Palette    int
}

func smokePastelColor(color [3]byte) string {
	rgb := [3]float64{float64(color[0]) / 255, float64(color[1]) / 255, float64(color[2]) / 255}
	minimum, maximum, maxIndex := rgb[0], rgb[0], 0
	for i := 1; i < len(rgb); i++ {
		minimum = math.Min(minimum, rgb[i])
		if rgb[i] > maximum {
			maximum, maxIndex = rgb[i], i
		}
	}
	lightness := (maximum + minimum) / 2
	delta := maximum - minimum
	hue, saturation := 0.0, 0.0
	if delta != 0 {
		if lightness < 0.5 {
			saturation = delta / (maximum + minimum)
		} else {
			saturation = delta / (2 - maximum - minimum)
		}
		d := [3]float64{}
		for i := range rgb {
			d[i] = ((maximum-rgb[i])/6 + maximum/2) / delta
		}
		switch maxIndex {
		case 0:
			hue = d[2] - d[1]
		case 1:
			hue = 1.0/3 + d[0] - d[2]
		case 2:
			hue = 2.0/3 + d[1] - d[0]
		}
		if hue < 0 {
			hue++
		} else if hue > 1 {
			hue--
		}
	}
	lightness += (1 - lightness) * 2 / 3
	if saturation == 0 {
		rgb = [3]float64{lightness, lightness, lightness}
	} else {
		high := lightness + saturation - saturation*lightness
		low := 2*lightness - high
		toRGB := func(h float64) float64 {
			if h < 0 {
				h++
			} else if h > 1 {
				h--
			}
			switch {
			case h*6 < 1:
				return low + (high-low)*6*h
			case h*2 < 1:
				return high
			case h*3 < 2:
				return low + (high-low)*(2.0/3-h)*6
			default:
				return low
			}
		}
		rgb = [3]float64{toRGB(hue + 1.0/3), toRGB(hue), toRGB(hue - 1.0/3)}
	}
	return fmt.Sprintf("#%02x%02x%02x", int(rgb[0]*255), int(rgb[1]*255), int(rgb[2]*255))
}

func smokeCustomLossColors(colors []smokeping.DetailLossColor, pings int) []smokeLossColor {
	var result []smokeLossColor
	for _, entry := range colors {
		if entry.Threshold > float64(pings) {
			continue
		}
		color := smokeLossColor{threshold: entry.Threshold,
			Median: fmt.Sprintf("#%02x%02x%02x", entry.Color[0], entry.Color[1], entry.Color[2]), Label: entry.Label}
		if entry.Threshold != 0 {
			color.background = smokePastelColor(entry.Color)
		}
		result = append(result, color)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].threshold < result[j].threshold })
	for i := range result {
		result[i].Palette = i % len(solarizedGraphPalette)
		if result[i].threshold > 0 && i == len(result)-1 {
			result[i].Palette = 3
		} else if result[i].threshold > 0 && i == 0 {
			result[i].Palette = 1
		} else if len(result) == 3 && i == 1 {
			result[i].Palette = 2
		}
		for j := 0; j < i; j++ {
			if result[j].Median == result[i].Median {
				result[i].Palette = result[j].Palette
				break
			}
		}
	}
	return result
}

func smokeCustomLossColor(colors []smokeLossColor, loss float64, pings int) smokeLossColor {
	if math.IsNaN(loss) || pings < 1 {
		return smokeLossColor{}
	}
	count := math.Nextafter(loss*float64(pings), math.Inf(-1))
	for _, entry := range colors {
		if count <= entry.threshold {
			return entry
		}
	}
	return smokeLossColor{}
}

type smokeColoredLine struct {
	Color, Points string
	Palette       int
}

func smokeColoredMedianLines(columns []smokeColumn) []smokeColoredLine {
	var result []smokeColoredLine
	var points []string
	color := ""
	palette := 0
	flush := func() {
		if len(points) > 1 {
			result = append(result, smokeColoredLine{Color: color, Points: strings.Join(points, " "), Palette: palette})
		}
		points = nil
	}
	for _, column := range columns {
		if !column.HasMedian || column.MedianColor == "" {
			flush()
			color = ""
			continue
		}
		if column.MedianColor != color || column.LossPalette != palette {
			flush()
			color = column.MedianColor
			palette = column.LossPalette
		}
		points = append(points, column.X+","+column.Median)
	}
	flush()
	return result
}
