package web

import (
	"encoding/json"
	"math"
	"strconv"

	client "github.com/prometheus/client_golang/prometheus"
)

type dashboardCollector struct {
	dashboard                          *Dashboard
	targets                            map[string]string
	timestamp, loss, latency           *client.Desc
	sent, replies, value, logTimestamp *client.Desc
}

// NewDashboardCollector exports current in-memory dashboard observations.
// targets maps native source IDs to their physical configuration paths.
func NewDashboardCollector(d *Dashboard, targets map[string]string) client.Collector {
	labels := []string{"source", "target", "host", "sender", "route", "hop"}
	paths := make(map[string]string, len(targets))
	for source, path := range targets {
		paths[source] = path
	}
	return &dashboardCollector{
		dashboard: d, targets: paths,
		timestamp:    client.NewDesc("ashtray_dashboard_measurement_timestamp_seconds", "Timestamp of the latest dashboard observation, not scrape time.", labels, nil),
		loss:         client.NewDesc("ashtray_dashboard_loss_ratio", "Loss fraction in the latest observed probe cycle.", labels, nil),
		latency:      client.NewDesc("ashtray_dashboard_latency_seconds", "Latest probe-cycle latency statistic; absent when unknown.", append(append([]string{}, labels...), "statistic"), nil),
		sent:         client.NewDesc("ashtray_dashboard_attempts", "Measurement attempts in the latest observed probe cycle.", labels, nil),
		replies:      client.NewDesc("ashtray_dashboard_successful_attempts", "Timed successful attempts in the latest observed probe cycle.", labels, nil),
		value:        client.NewDesc("ashtray_dashboard_log_value", "Latest numeric logparse value, in its configured units.", append(append([]string{}, labels...), "field"), nil),
		logTimestamp: client.NewDesc("ashtray_dashboard_log_timestamp_seconds", "Timestamp of the latest numeric logparse value.", append(append([]string{}, labels...), "field"), nil),
	}
}

func (c *dashboardCollector) Describe(ch chan<- *client.Desc) {
	for _, d := range []*client.Desc{c.timestamp, c.loss, c.latency, c.sent, c.replies, c.value, c.logTimestamp} {
		ch <- d
	}
}

func (c *dashboardCollector) Collect(ch chan<- client.Metric) {
	c.dashboard.mu.RLock()
	defer c.dashboard.mu.RUnlock()
	for key, history := range c.dashboard.targets {
		if len(history) == 0 {
			continue
		}
		s := history[len(history)-1]
		if key.metric != "" {
			records := c.dashboard.records[targetKey{source: key.source, host: key.host}]
			if len(records) == 0 || records[len(records)-1].sequence != s.sequence {
				continue
			}
		}
		hop := ""
		if key.route != "" {
			routes := c.dashboard.routes[targetKey{source: key.source, host: key.route}]
			if len(routes) == 0 || routes[len(routes)-1].sequence != s.sequence {
				continue
			}
			hop = strconv.Itoa(s.hop + 1)
		}
		source, sender := key.source, ""
		if remote, ok := c.dashboard.remoteSmoke[targetKey{source: key.source, host: key.host}]; ok {
			source, sender = remote.LocalSource, remote.SenderIdentity
		}
		target := c.targets[source]
		if target == "" {
			target = source
		}
		labels := []string{source, target, key.host, sender, key.route, hop}
		metric := func(desc *client.Desc, value float64, extra ...string) {
			values := append(append([]string{}, labels...), extra...)
			ch <- client.MustNewConstMetric(desc, client.GaugeValue, value, values...)
		}
		if key.metric != "" {
			metric(c.value, s.avg, key.metric)
			metric(c.logTimestamp, s.ts, key.metric)
			continue
		}
		metric(c.timestamp, s.ts)
		metric(c.loss, s.loss)
		if s.hasLatency {
			metric(c.latency, s.min/1000, "minimum")
			metric(c.latency, s.avg/1000, "average")
			metric(c.latency, s.max/1000, "maximum")
		}
		var row struct {
			Count  json.Number `json:"cnt"`
			Data   []float64   `json:"data"`
			Median *float64    `json:"median"`
			Last   *float64    `json:"last"`
		}
		if json.Unmarshal(s.raw, &row) != nil {
			continue
		}
		if count, err := row.Count.Float64(); err == nil && count >= 0 && !math.IsInf(count, 0) && !math.IsNaN(count) {
			metric(c.sent, count)
		}
		for name, value := range map[string]*float64{"median": row.Median, "last": row.Last} {
			if s.hasLatency && value != nil && *value >= 0 && !math.IsNaN(*value) && !math.IsInf(*value, 0) {
				metric(c.latency, *value/1000, name)
			}
		}
		if row.Data != nil {
			var mean, square float64
			valid := true
			for i, value := range row.Data {
				if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
					valid = false
					break
				}
				delta := value/1000 - mean
				mean += delta / float64(i+1)
				square += delta * (value/1000 - mean)
			}
			if valid {
				metric(c.replies, float64(len(row.Data)))
				if len(row.Data) != 0 && !math.IsInf(square, 0) && !math.IsNaN(square) {
					metric(c.latency, math.Sqrt(math.Max(square/float64(len(row.Data)), 0)), "reply_stddev")
				}
			}
		}
	}
}
