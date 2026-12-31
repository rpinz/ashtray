package web

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"github.com/rpinz/ashtray/internal/logging"
)

type mtrWhisker struct {
	X, MinY, MaxY string
}

type mtrHop struct {
	Host, Average, Minimum, Maximum, Loss string
	Color                                 string
	LossX, LossY, LossHeight              string
	HasLoss                               bool
	Whiskers                              []mtrWhisker
}

type mtrRoute struct {
	Host, Name   string
	Hops         []mtrHop
	LatencyTicks [5]string
	HopTicks     []mtrHopTick
}

type mtrHopTick struct {
	X, Percent, Label string
}

type mtrValue struct {
	min, max, avg, loss float64
	hasLatency          bool
}

type mtrRecord struct {
	Hops []string                   `json:"hops"`
	Data map[string]json.RawMessage `json:"data"`
}

func mtrPoint(raw json.RawMessage) (mtrValue, error) {
	var row map[string]any
	if err := json.Unmarshal(raw, &row); err != nil {
		return mtrValue{}, err
	}
	loss, err := number(row["loss"])
	if err != nil {
		return mtrValue{}, err
	}
	point := mtrValue{loss: loss}
	if _, ok := row["avg"]; !ok {
		return point, nil
	}
	if point.avg, err = number(row["avg"]); err != nil {
		return mtrValue{}, err
	}
	if point.min, err = number(row["min"]); err != nil {
		return mtrValue{}, err
	}
	if point.max, err = number(row["max"]); err != nil {
		return mtrValue{}, err
	}
	point.hasLatency = true
	return point, nil
}

// mtrRoutes is called with the dashboard read lock held.
func (d *Dashboard) mtrRoutes(source, group string) []mtrRoute {
	var keys []targetKey
	for key := range d.routes {
		if key.source != source {
			continue
		}
		for _, name := range d.labels[key].Groups {
			if name == group {
				keys = append(keys, key)
				break
			}
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].host < keys[j].host })
	var result []mtrRoute
	for _, key := range keys {
		history := d.routes[key]
		records := make([]mtrRecord, 0, len(history))
		for _, sample := range history {
			var record mtrRecord
			if err := json.Unmarshal(sample.raw, &record); err != nil {
				logging.Printf("vodka", "ERROR", "MTR %q %q: invalid stored record: %v", source, key.host, err)
				continue
			}
			records = append(records, record)
		}
		if len(records) == 0 {
			continue
		}
		latest := records[len(records)-1]
		route := mtrRoute{Host: key.host, Name: d.labels[key].Name}
		if details, ok := d.labels[key].GroupDetails[group]; ok {
			route.Name = details.Name
		}
		if route.Name == "" {
			route.Name = key.host
		}
		values := make(map[string][]mtrValue, len(latest.Hops))
		current := make(map[string]mtrValue, len(latest.Hops))
		maximum := 0.0
		hasLatency := false
		for index, record := range records {
			for _, host := range latest.Hops {
				raw, exists := record.Data[host]
				if !exists {
					continue
				}
				point, err := mtrPoint(raw)
				if err != nil {
					logging.Printf("vodka", "ERROR", "MTR %q %q hop %q: invalid stored point: %v", source, key.host, host, err)
					continue
				}
				values[host] = append(values[host], point)
				if point.hasLatency && point.max > maximum {
					maximum = point.max
				}
				hasLatency = hasLatency || point.hasLatency
				if index == len(records)-1 {
					current[host] = point
				}
			}
		}
		if maximum == 0 {
			maximum = 1
		}
		route.LatencyTicks = graphValueTicks(0, maximum, "", hasLatency)
		format := func(value float64) string { return strconv.FormatFloat(value, 'f', 2, 64) }
		for i, host := range latest.Hops {
			x := (float64(i) + 0.5) * 300 / float64(len(latest.Hops))
			if len(latest.Hops) <= 5 || i == 0 || i == len(latest.Hops)-1 ||
				i == (len(latest.Hops)-1)/4 || i == (len(latest.Hops)-1)/2 || i == 3*(len(latest.Hops)-1)/4 {
				route.HopTicks = append(route.HopTicks, mtrHopTick{X: format(x), Percent: format(x / 3), Label: strconv.Itoa(i + 1)})
			}
			hop := mtrHop{Host: host, Average: "-", Minimum: "-", Maximum: "-", Loss: "-", Color: solarizedGraphPalette[i%len(solarizedGraphPalette)]}
			for _, point := range values[host] {
				if point.hasLatency {
					hop.Whiskers = append(hop.Whiskers, mtrWhisker{
						X: format(x), MinY: format(95 - fraction(point.min, 0, maximum)*90),
						MaxY: format(95 - fraction(point.max, 0, maximum)*90),
					})
				}
			}
			if point, exists := current[host]; exists {
				hop.HasLoss = true
				hop.Loss = fmt.Sprintf("%.1f%%", point.loss*100)
				hop.LossX = format(x + 3)
				hop.LossY = format(95 - point.loss*90)
				hop.LossHeight = format(point.loss * 90)
				if point.hasLatency {
					hop.Average = fmt.Sprintf("%.2f ms", point.avg)
					hop.Minimum = fmt.Sprintf("%.2f ms", point.min)
					hop.Maximum = fmt.Sprintf("%.2f ms", point.max)
				}
			}
			route.Hops = append(route.Hops, hop)
		}
		result = append(result, route)
	}
	return result
}
