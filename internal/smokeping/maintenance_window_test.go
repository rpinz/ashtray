package smokeping

import (
	"testing"
	"time"
)

func TestMaintenancePlanDisabledByDefault(t *testing.T) {
	var zero MaintenancePlan
	if decision := zero.DecisionAt("target", "sender", time.Now()); decision.SuppressNotifications ||
		decision.PauseMeasurements || len(decision.ActiveWindows) != 0 {
		t.Fatalf("zero plan is active: %#v", decision)
	}

	plan, err := NewMaintenancePlan(MaintenanceConfig{Windows: []MaintenanceWindow{{
		ID: "disabled", Start: time.Now().UTC(), End: time.Now().UTC().Add(time.Hour),
		Action: MaintenancePauseMeasurements,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if decision := plan.DecisionAt("target", "sender", time.Now().UTC()); decision.PauseMeasurements {
		t.Fatalf("disabled configuration had an effect: %#v", decision)
	}
}

func TestMaintenanceWindowBoundariesAndScope(t *testing.T) {
	start, err := ParseMaintenanceTime("2026-12-15T20:00:00-05:00")
	if err != nil {
		t.Fatal(err)
	}
	end, err := ParseMaintenanceTime("2026-12-15T21:00:00-05:00")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := NewMaintenancePlan(MaintenanceConfig{Enabled: true, Windows: []MaintenanceWindow{{
		ID: "sender-maintenance", Start: start, End: end,
		Targets: []string{"site-a"}, Senders: []string{"edge-1"},
		Action: MaintenanceSuppressNotifications,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{start, start.Add(time.Minute), end.Add(-time.Nanosecond)} {
		decision := plan.DecisionAt("site-a", "edge-1", at)
		if !decision.SuppressNotifications || decision.PauseMeasurements ||
			len(decision.ActiveWindows) != 1 || decision.ActiveWindows[0] != "sender-maintenance" ||
			len(decision.Reconciliation) != 1 || decision.Reconciliation[0] != MaintenanceReconcileNotificationMismatch {
			t.Errorf("expected suppression for matching in-window assignment at %s: %#v", at, decision)
		}
	}
	for _, test := range []struct {
		target, sender string
		at             time.Time
	}{
		{"site-b", "edge-1", start.Add(time.Minute)},
		{"site-a", "edge-2", start.Add(time.Minute)},
		{"site-a", "edge-1", start.Add(-time.Nanosecond)},
		{"site-a", "edge-1", end},
	} {
		if decision := plan.DecisionAt(test.target, test.sender, test.at); decision.SuppressNotifications {
			t.Errorf("unexpected maintenance match for %#v: %#v", test, decision)
		}
	}
}

func TestMaintenanceOverlappingActionsAndReconciliation(t *testing.T) {
	start := time.Date(2026, 12, 15, 20, 0, 0, 0, time.UTC)
	plan, err := NewMaintenancePlan(MaintenanceConfig{Enabled: true, Windows: []MaintenanceWindow{
		{ID: "silence", Start: start, End: start.Add(time.Hour), Action: MaintenanceSuppressNotifications},
		{ID: "pause", Start: start.Add(15 * time.Minute), End: start.Add(45 * time.Minute),
			Targets: []string{"site-a"}, Action: MaintenancePauseMeasurements},
	}})
	if err != nil {
		t.Fatal(err)
	}
	decision := plan.DecisionAt("site-a", "sender", start.Add(30*time.Minute))
	if !decision.SuppressNotifications || !decision.PauseMeasurements ||
		len(decision.ActiveWindows) != 2 || len(decision.Reconciliation) != 2 ||
		decision.Reconciliation[0] != MaintenanceReconcileNotificationMismatch ||
		decision.Reconciliation[1] != MaintenanceReconcileOnFreshMeasurement {
		t.Fatalf("overlapping actions were not combined: %#v", decision)
	}
	if decision := plan.DecisionAt("site-b", "sender", start.Add(30*time.Minute)); decision.PauseMeasurements {
		t.Fatalf("scoped pause matched another target: %#v", decision)
	}
}

func TestMaintenanceRejectsUnboundedOrImplicitWindows(t *testing.T) {
	start := time.Date(2026, 12, 15, 20, 0, 0, 0, time.UTC)
	valid := MaintenanceWindow{ID: "bounded", Start: start, End: start.Add(time.Hour), Action: MaintenancePauseMeasurements}
	tests := []struct {
		name   string
		window MaintenanceWindow
	}{
		{"missing action", func() MaintenanceWindow { w := valid; w.Action = ""; return w }()},
		{"end before start", func() MaintenanceWindow { w := valid; w.End = start; return w }()},
		{"duration too long", func() MaintenanceWindow { w := valid; w.End = start.Add(31*24*time.Hour + time.Second); return w }()},
		{"implicit local zone", func() MaintenanceWindow {
			w := valid
			w.Start = time.Date(2026, 12, 15, 20, 0, 0, 0, time.Local)
			return w
		}()},
		{"empty ID", func() MaintenanceWindow { w := valid; w.ID = ""; return w }()},
		{"invalid scope", func() MaintenanceWindow { w := valid; w.Targets = []string{" "}; return w }()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := NewMaintenancePlan(MaintenanceConfig{Enabled: true, Windows: []MaintenanceWindow{test.window}}); err == nil {
				t.Fatal("expected invalid maintenance window to be rejected")
			}
		})
	}
	for _, value := range []string{"2026-12-15T20:00:00", "not-a-time"} {
		if _, err := ParseMaintenanceTime(value); err == nil {
			t.Errorf("accepted timestamp without explicit zone: %q", value)
		}
	}
}

func TestMaintenancePlanCopiesScopeAndCombinesSenderScopes(t *testing.T) {
	start := time.Date(2026, 12, 15, 20, 0, 0, 0, time.UTC)
	targets := []string{"site-a"}
	senders := []string{"edge-1"}
	plan, err := NewMaintenancePlan(MaintenanceConfig{Enabled: true, Windows: []MaintenanceWindow{{
		ID: "scoped", Start: start, End: start.Add(time.Hour), Targets: targets, Senders: senders,
		Action: MaintenancePauseMeasurements,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	targets[0], senders[0] = "changed", "changed"
	if !plan.DecisionAt("site-a", "edge-1", start.Add(time.Minute)).PauseMeasurements {
		t.Fatal("plan scope changed with caller-owned slices")
	}
	if decision := plan.DecisionAt("site-a", "", start.Add(time.Minute)); decision.PauseMeasurements {
		t.Fatalf("sender-scoped window matched a missing sender: %#v", decision)
	}
}
