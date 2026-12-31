package prometheus

import (
	"errors"
	"time"

	client "github.com/prometheus/client_golang/prometheus"
	"github.com/rpinz/ashtray/internal/smokeping"
)

type SenderFreshnessTarget struct {
	Sender, Target string
	Freshness      *smokeping.SenderFreshness
}

type senderFreshnessCollector struct {
	desc    *client.Desc
	targets []SenderFreshnessTarget
}

func (c *senderFreshnessCollector) Describe(ch chan<- *client.Desc) {
	ch <- c.desc
}

func (c *senderFreshnessCollector) Collect(ch chan<- client.Metric) {
	now := time.Now()
	for _, target := range c.targets {
		current := target.Freshness.Status(now)
		for _, state := range []smokeping.SenderFreshnessStatus{smokeping.SenderUnknown, smokeping.SenderFresh, smokeping.SenderStale} {
			value := 0.0
			if current == state {
				value = 1
			}
			ch <- client.MustNewConstMetric(c.desc, client.GaugeValue, value, target.Sender, target.Target, string(state))
		}
	}
}

// ConfigureSenderFreshness adds a read-only snapshot of receiver observations.
func (o *Output) ConfigureSenderFreshness(targets []SenderFreshnessTarget) error {
	if len(targets) == 0 {
		return nil
	}
	seen := make(map[[2]string]bool, len(targets))
	for _, target := range targets {
		key := [2]string{target.Sender, target.Target}
		if target.Sender == "" || target.Target == "" || target.Freshness == nil || seen[key] {
			return errors.New("invalid or duplicate sender freshness target")
		}
		seen[key] = true
	}
	collector := &senderFreshnessCollector{
		desc:    client.NewDesc("ashtray_sender_measurement_freshness", "Freshness of accepted sender measurements; this is not sender or target health.", []string{"sender", "target", "state"}, nil),
		targets: append([]SenderFreshnessTarget(nil), targets...),
	}
	return o.registry.Register(collector)
}
