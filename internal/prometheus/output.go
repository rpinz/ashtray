// Package prometheus exposes fping measurements as Prometheus metrics.
package prometheus

import (
	"fmt"
	"net/http"

	client "github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/rpinz/ashtray/internal/message"
)

// Output collects fping measurements in a private registry.
type Output struct {
	registry *client.Registry
	minimum  *client.SummaryVec
	maximum  *client.SummaryVec
	average  *client.SummaryVec
	sent     *client.CounterVec
	loss     *client.GaugeVec
}

// New creates an independent metrics output.
func New() *Output {
	o := &Output{
		registry: client.NewRegistry(),
		minimum:  client.NewSummaryVec(client.SummaryOpts{Name: "minimum_latency_milliseconds", Help: "Minimum latency in milliseconds."}, []string{"host"}),
		maximum:  client.NewSummaryVec(client.SummaryOpts{Name: "maximum_latency_milliseconds", Help: "Maximum latency in milliseconds."}, []string{"host"}),
		average:  client.NewSummaryVec(client.SummaryOpts{Name: "average_latency_milliseconds", Help: "Average latency in milliseconds."}, []string{"host"}),
		sent:     client.NewCounterVec(client.CounterOpts{Name: "number_of_packets_sent_total", Help: "Number of pings sent to host."}, []string{"host"}),
		loss:     client.NewGaugeVec(client.GaugeOpts{Name: "packet_loss", Help: "% packet loss to host (0-100)"}, []string{"host"}),
	}
	o.registry.MustRegister(o.minimum, o.maximum, o.average, o.sent, o.loss)
	return o
}

// Handler serves the Prometheus exposition format.
func (o *Output) Handler() http.Handler {
	return promhttp.HandlerFor(o.registry, promhttp.HandlerOpts{})
}

// RegisterCollector adds a collector to this output's private registry.
func (o *Output) RegisterCollector(collector client.Collector) error {
	return o.registry.Register(collector)
}

// Emit records each host's latency, packet count and packet loss.
func (o *Output) Emit(msg message.Message) error {
	type update struct {
		host       string
		min, max   float64
		avg, count float64
		loss       float64
		hasLatency bool
	}
	updates := make([]update, 0, len(msg.Data))
	for i, row := range msg.Data {
		if row == nil {
			continue
		}
		host, ok := row["host"].(string)
		if !ok || host == "" {
			return fmt.Errorf("row %d: missing host", i)
		}
		count, err := number(row["cnt"])
		if err != nil || count < 0 {
			return fmt.Errorf("row %d: invalid packet count", i)
		}
		loss, err := number(row["loss"])
		if err != nil || loss < 0 || loss > 1 {
			return fmt.Errorf("row %d: invalid packet loss", i)
		}
		u := update{host: host, count: count, loss: loss}
		if _, ok := row["min"]; ok {
			u.min, err = number(row["min"])
			if err != nil {
				return fmt.Errorf("row %d: invalid minimum", i)
			}
			u.max, err = number(row["max"])
			if err != nil {
				return fmt.Errorf("row %d: invalid maximum", i)
			}
			u.avg, err = number(row["avg"])
			if err != nil || u.min < 0 || u.min > u.avg || u.avg > u.max {
				return fmt.Errorf("row %d: invalid latency range", i)
			}
			u.hasLatency = true
		} else if loss != 1 {
			return fmt.Errorf("row %d: missing latency for incomplete packet loss", i)
		}
		updates = append(updates, u)
	}
	for _, u := range updates {
		if u.hasLatency {
			o.minimum.WithLabelValues(u.host).Observe(u.min)
			o.maximum.WithLabelValues(u.host).Observe(u.max)
			o.average.WithLabelValues(u.host).Observe(u.avg)
		}
		o.sent.WithLabelValues(u.host).Add(u.count)
		o.loss.WithLabelValues(u.host).Set(u.loss * 100)
	}
	return nil
}

func number(value any) (float64, error) {
	return message.Number(value)
}
