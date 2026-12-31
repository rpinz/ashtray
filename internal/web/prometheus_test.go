package web

import (
	"strings"
	"testing"

	client "github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func TestDashboardPrometheusMeasurements(t *testing.T) {
	d, _ := NewDashboard(5)
	d.ConfigureRemoteSmokeTargets([]RemoteSmokeTarget{{Source: "native~edge", LocalSource: "native", Host: "h", SenderIdentity: "edge"}})
	registry := client.NewRegistry()
	if err := registry.Register(NewDashboardCollector(d, map[string]string{"native": "site/router"})); err != nil {
		t.Fatal(err)
	}
	emit := func(msg Message) {
		t.Helper()
		if err := d.Emit(msg); err != nil {
			t.Fatal(err)
		}
	}
	row := map[string]any{"host": "h", "cnt": 3, "loss": 1.0 / 3, "data": []float64{1, 3}, "min": 1, "avg": 2, "max": 3, "median": 3, "last": 3}
	emit(Message{Type: "fping", Source: "native", TS: 10, Data: []map[string]any{row}})
	emit(Message{Type: "fping", Source: "native~edge", TS: 11, Data: []map[string]any{row}})
	emit(Message{Type: "logparse", Source: "logs", TS: 12, Data: []map[string]any{{"path": "/log", "load": 4, "up": true}}})
	emit(Message{Type: "fping_mtr", Source: "mtr", TS: 13, Data: []map[string]any{{
		"host": "destination", "hops": []string{"hop1"}, "data": map[string]any{"hop1": map[string]any{"host": "hop1", "loss": 1.0}},
	}}})
	gather := func() map[string][]*dto.Metric {
		t.Helper()
		families, err := registry.Gather()
		if err != nil {
			t.Fatal(err)
		}
		result := make(map[string][]*dto.Metric)
		for _, family := range families {
			result[family.GetName()] = family.Metric
		}
		return result
	}
	find := func(metrics []*dto.Metric, labels map[string]string, want float64) {
		t.Helper()
		for _, metric := range metrics {
			actual := make(map[string]string)
			for _, label := range metric.Label {
				actual[label.GetName()] = label.GetValue()
			}
			matches := true
			for k, v := range labels {
				matches = matches && actual[k] == v
			}
			if matches && metric.GetGauge().GetValue() == want {
				return
			}
		}
		t.Errorf("missing metric labels %v value %v in %v", labels, want, metrics)
	}
	values := gather()
	find(values["ashtray_dashboard_latency_seconds"], map[string]string{"target": "site/router", "sender": "", "statistic": "median"}, .003)
	find(values["ashtray_dashboard_latency_seconds"], map[string]string{"target": "site/router", "sender": "edge", "statistic": "reply_stddev"}, .001)
	find(values["ashtray_dashboard_loss_ratio"], map[string]string{"source": "native", "sender": "edge"}, 1.0/3)
	find(values["ashtray_dashboard_attempts"], map[string]string{"source": "native", "sender": ""}, 3)
	find(values["ashtray_dashboard_successful_attempts"], map[string]string{"source": "native", "sender": ""}, 2)
	find(values["ashtray_dashboard_log_value"], map[string]string{"source": "logs", "field": "load"}, 4)
	find(values["ashtray_dashboard_log_value"], map[string]string{"source": "logs", "field": "up"}, 1)
	find(values["ashtray_dashboard_loss_ratio"], map[string]string{"source": "mtr", "route": "destination", "hop": "1"}, 1)

	emit(Message{Type: "fping", Source: "native", TS: 14, Data: []map[string]any{{"host": "h", "cnt": 3, "loss": 1.0, "data": []float64{}}}})
	emit(Message{Type: "logparse", Source: "logs", TS: 15, Data: []map[string]any{{"path": "/log", "up": false}}})
	emit(Message{Type: "fping_mtr", Source: "mtr", TS: 16, Data: []map[string]any{{
		"host": "destination", "hops": []string{"hop2"}, "data": map[string]any{"hop2": map[string]any{"host": "hop2", "loss": 1.0}},
	}}})
	values = gather()
	find(values["ashtray_dashboard_loss_ratio"], map[string]string{"source": "native", "sender": ""}, 1)
	find(values["ashtray_dashboard_successful_attempts"], map[string]string{"source": "native", "sender": ""}, 0)
	for _, name := range []string{"ashtray_dashboard_latency_seconds", "ashtray_dashboard_log_value", "ashtray_dashboard_loss_ratio"} {
		for _, metric := range values[name] {
			var source, sender, host, field string
			for _, label := range metric.Label {
				switch label.GetName() {
				case "source":
					source = label.GetValue()
				case "sender":
					sender = label.GetValue()
				case "host":
					host = label.GetValue()
				case "field":
					field = label.GetValue()
				}
			}
			if (name == "ashtray_dashboard_latency_seconds" && source == "native" && sender == "") ||
				(name == "ashtray_dashboard_log_value" && field == "load") ||
				(name == "ashtray_dashboard_loss_ratio" && source == "mtr" && strings.EqualFold(host, "hop1")) {
				t.Errorf("stale or unknown measurement retained: %s %v", name, metric)
			}
		}
	}
}
