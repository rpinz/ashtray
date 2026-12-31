package app

import (
	"time"

	client "github.com/prometheus/client_golang/prometheus"
)

type dashboardStatusCollector struct {
	readiness                               *readinessTracker
	maintenance                             *MaintenancePause
	status, output, check, receiver, window *client.Desc
}

func newDashboardStatusCollector(readiness *readinessTracker, maintenance *MaintenancePause) client.Collector {
	return &dashboardStatusCollector{
		readiness: readiness, maintenance: maintenance,
		status:   client.NewDesc("ashtray_runtime_status", "Runtime readiness status; not a target health check.", []string{"state"}, nil),
		output:   client.NewDesc("ashtray_output_status", "Last observed probe-output processing state.", []string{"source", "output", "state"}, nil),
		check:    client.NewDesc("ashtray_receiver_persistence_status", "Last observed receiver persistence state.", []string{"assignment", "state"}, nil),
		receiver: client.NewDesc("ashtray_delivery_status", "Observed delivery state; unknown does not imply receiver health.", []string{"output", "state"}, nil),
		window:   client.NewDesc("ashtray_maintenance_scheduled", "Whether the configured maintenance window is active; not proof of target health or sender participation.", []string{"target", "sender", "action"}, nil),
	}
}

func (c *dashboardStatusCollector) Describe(ch chan<- *client.Desc) {
	for _, desc := range []*client.Desc{c.status, c.output, c.check, c.receiver, c.window} {
		ch <- desc
	}
}

func (c *dashboardStatusCollector) Collect(ch chan<- client.Metric) {
	snapshot := c.readiness.snapshot()
	emitStates := func(desc *client.Desc, current string, states []string, labels ...string) {
		for _, state := range states {
			value := 0.0
			if current == state {
				value = 1
			}
			values := append(append([]string{}, labels...), state)
			ch <- client.MustNewConstMetric(desc, client.GaugeValue, value, values...)
		}
	}
	emitStates(c.status, snapshot.Status, []string{"starting", "ready", "unknown", "degraded", "stopping"})
	states := []string{"unknown", "ok", "error"}
	for source, outputs := range snapshot.Outputs {
		for name, status := range outputs {
			emitStates(c.output, status.State, states, source, name)
		}
	}
	for name, status := range snapshot.Checks {
		emitStates(c.check, status.State, states, name)
	}
	for name, status := range snapshot.Receivers {
		emitStates(c.receiver, status.State, states, name)
	}
	for _, target := range c.maintenance.StatusAt(time.Now()).Targets {
		action, value := "pause-measurements", 0.0
		if target.Suppression {
			action = "suppress-notifications"
		}
		if target.Active {
			value = 1
		}
		ch <- client.MustNewConstMetric(c.window, client.GaugeValue, value, target.Path, target.Sender, action)
	}
}
