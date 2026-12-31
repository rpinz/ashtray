package web

import (
	"fmt"
	"math"
	"sort"

	"github.com/rpinz/ashtray/internal/smokeping"
)

type smokeUptimeColor struct {
	Threshold float64
	Color     string
	Label     string
	Palette   int
}

func smokeUptimeColors(configured []smokeping.DetailUptimeColor) []smokeUptimeColor {
	if len(configured) == 0 {
		return []smokeUptimeColor{
			{3600, "#ffd3d3", "<1h", 0}, {7200, "#ffe4c7", "<2h", 0}, {21600, "#fff9ba", "<6h", 0},
			{43200, "#f3ffc0", "<12h", 0}, {86400, "#e1ffcc", "<1d", 0}, {604800, "#bbffcb", "<1w", 0},
			{2592000, "#bafff5", "<1m", 0}, {1e100, "#daecff", ">1m", 0},
		}
	}
	colors := make([]smokeUptimeColor, 0, len(configured))
	for _, entry := range configured {
		colors = append(colors, smokeUptimeColor{Threshold: entry.Threshold, Color: fmt.Sprintf("#%02x%02x%02x", entry.Color[0], entry.Color[1], entry.Color[2]), Label: entry.Label})
	}
	sort.Slice(colors, func(i, j int) bool { return colors[i].Threshold < colors[j].Threshold })
	for i := range colors {
		colors[i].Palette = i % len(solarizedGraphPalette)
		for j := 0; j < i; j++ {
			if colors[j].Color == colors[i].Color {
				colors[i].Palette = colors[j].Palette
				break
			}
		}
	}
	return colors
}

func smokeUptimeColorFor(colors []smokeUptimeColor, seconds float64) string {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 {
		return ""
	}
	for i, entry := range colors {
		if seconds < entry.Threshold || (i == len(colors)-1 && seconds == entry.Threshold) {
			return entry.Color
		}
	}
	return ""
}
