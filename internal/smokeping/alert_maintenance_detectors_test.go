package smokeping

import (
	"context"
	"testing"
	"time"
)

func TestMaintenanceNumericDetectorsPreserveUnknownAcrossRestart(t *testing.T) {
	start := time.Date(2030, 1, 2, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	for _, local := range []bool{false, true} {
		for _, tc := range []struct {
			name, kind, pattern string
			length              int
		}{
			{"rtt", "rtt", ">10,>10", 2},
			{"loss-gap", "loss", ">0%,*2*,>0%", 4},
			{"rtt-gap", "rtt", ">10,*2*,>10", 4},
		} {
			t.Run(map[bool]string{true: "local", false: "receiver"}[local]+"/"+tc.name, func(t *testing.T) {
				cfg := maintenanceAlertFixture(t, start, end, "https://127.0.0.1:1/hook")
				alert := cfg.Alerts["loss"]
				var err error
				alert.Type = tc.kind
				alert.Pattern, err = CompilePattern(tc.kind, tc.pattern)
				if err != nil {
					t.Fatal(err)
				}

				cfg.Alerts["loss"] = alert
				if local {
					cfg.Sender, cfg.LocalMaintenance = "", true
					cfg.Maintenance, err = NewMaintenancePlan(MaintenanceConfig{Enabled: true, Windows: []MaintenanceWindow{{
						ID: "local", Start: start, End: end, Targets: []string{cfg.Target.Path}, Action: MaintenanceSuppressNotifications,
					}}})
					if err != nil {
						t.Fatal(err)
					}
				}
				now := start.Add(-time.Second)
				open := func() *AlertOutput {
					out := openTestAlert(t, cfg)
					out.maintenanceNow = func() time.Time { return now }
					return out
				}
				out := open()
				ts := int64(100)
				emit := func(high, unknown bool) {
					t.Helper()
					msg := durableSample(ts, 0)
					ts++
					if high {
						msg.Data[0]["loss"], msg.Data[0]["median"] = 1.0, 20.0
						if tc.kind == "rtt" {
							delete(msg.Data[0], "loss")
						} else {
							delete(msg.Data[0], "median")
						}
					} else {
						msg.Data[0]["median"] = 1.0
					}
					if unknown {
						if tc.kind == "rtt" {
							msg.Data[0]["loss"] = 1.0
							delete(msg.Data[0], "median")
						} else {
							delete(msg.Data[0], "loss")
						}
					}
					if err := out.Emit(msg); err != nil {
						t.Fatal(err)
					}
				}
				for i := 0; i < tc.length; i++ {
					emit(true, false)
					if i < tc.length-1 && out.durable.state.Maintenance.Known {
						t.Fatal("incomplete maximum history considered known")
					}
				}
				if !out.durable.state.Maintenance.Active || len(out.durable.state.Jobs) != 1 {
					t.Fatal("known active detector did not queue raise")
				}
				now = start
				emit(false, true)
				if out.durable.state.Maintenance.Known {
					t.Fatal("unknown detector input considered known")
				}
				if err := out.Close(); err != nil {
					t.Fatal(err)
				}
				out = open()
				defer func() { _ = out.Close() }()
				now = end
				if err := out.reconcileMaintenanceAt(); err != nil {
					t.Fatal(err)
				}
				if len(out.durable.state.Jobs) != 1 {
					t.Fatal("unknown state queued a clear")
				}
				for i := 0; i < tc.length; i++ {
					emit(false, false)
					if i < tc.length-1 && len(out.durable.state.Jobs) != 1 {
						t.Fatal("unknown aged out too early")
					}
				}
				if len(out.durable.state.Jobs) != 2 || out.durable.state.Maintenance.Queued {
					t.Fatal("known recovery did not queue clear")
				}
				out.retryDelivery(context.Background())
				if len(out.durable.state.Jobs) != 2 {
					t.Fatal("failed delivery did not remain durably queued")
				}
				if err := out.Close(); err != nil {
					t.Fatal(err)
				}
				out = open()
				if len(out.durable.state.Jobs) != 2 {
					t.Fatal("restart lost queued transitions")
				}
			})
		}
	}
}
