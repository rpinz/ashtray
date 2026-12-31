package smokeping

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxMaintenanceWindows        = 256
	maxMaintenanceWindowDuration = 31 * 24 * time.Hour
	maxMaintenanceWindowID       = 128
	maxMaintenanceScopeValues    = 256
	maxMaintenanceScopeValue     = 1024
)

// MaintenanceAction selects the single operation a maintenance window opts in to.
type MaintenanceAction string

const (
	// MaintenanceSuppressNotifications keeps measurements and detector evaluation
	// running, but asks the caller not to deliver notifications during the window.
	MaintenanceSuppressNotifications MaintenanceAction = "suppress-notifications"
	// MaintenancePauseMeasurements asks the caller not to run measurements during
	// the window. Detector state must remain unchanged until a real measurement is
	// accepted after the window.
	MaintenancePauseMeasurements MaintenanceAction = "pause-measurements"
)

// MaintenanceReconciliation describes how the caller must resume after a window.
type MaintenanceReconciliation string

const (
	// MaintenanceReconcileNotificationMismatch means the reconciler compares
	// current detector state with last notified state at window exit and emits
	// only the required transition. An unknown detector state can never clear.
	MaintenanceReconcileNotificationMismatch MaintenanceReconciliation = "reconcile-notification-mismatch"
	// MaintenanceReconcileOnFreshMeasurement means resume from preserved detector
	// state only when a real measurement arrives; never infer recovery from the
	// time spent paused or synthesize samples for the gap.
	MaintenanceReconcileOnFreshMeasurement MaintenanceReconciliation = "reconcile-on-fresh-measurement"
)

// ReconcileAfterWindow returns the required post-window policy for an action.
// The boolean is false for an unknown action.
func (action MaintenanceAction) ReconcileAfterWindow() (MaintenanceReconciliation, bool) {
	switch action {
	case MaintenanceSuppressNotifications:
		return MaintenanceReconcileNotificationMismatch, true
	case MaintenancePauseMeasurements:
		return MaintenanceReconcileOnFreshMeasurement, true
	default:
		return "", false
	}
}

// MaintenanceWindow is an absolute, half-open [Start, End) interval. An empty
// Targets or Senders list matches all values in that dimension. Start and End
// must carry an explicit time zone (UTC, a fixed zone, or a named location).
type MaintenanceWindow struct {
	ID      string
	Start   time.Time
	End     time.Time
	Targets []string
	Senders []string
	Action  MaintenanceAction
}

// MaintenanceConfig is disabled by default. Windows have no effect unless
// Enabled is explicitly set to true.
type MaintenanceConfig struct {
	Enabled bool
	Windows []MaintenanceWindow
}

// MaintenanceDecision is the combined effect of all matching active windows.
// Overlapping windows combine independently: either action can be active, and
// both may be true if both kinds of window overlap.
type MaintenanceDecision struct {
	SuppressNotifications bool
	PauseMeasurements     bool
	ActiveWindows         []string
	Reconciliation        []MaintenanceReconciliation
}

// MaintenancePlan is an immutable, validated maintenance schedule. Its zero
// value is disabled.
type MaintenancePlan struct {
	enabled           bool
	windows           []MaintenanceWindow
	receiverFreshness map[maintenanceReceiverKey]time.Duration
}

// ParseMaintenanceTime parses an absolute RFC3339 timestamp with an explicit
// UTC designator or numeric offset. The returned time is normalized to UTC.
func ParseMaintenanceTime(value string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid maintenance timestamp %q: %w", value, err)
	}
	if !strings.HasSuffix(value, "Z") && !hasRFC3339Offset(value) {
		return time.Time{}, fmt.Errorf("maintenance timestamp %q requires an explicit UTC offset", value)
	}
	return parsed.UTC(), nil
}

func hasRFC3339Offset(value string) bool {
	if len(value) < len("2006-01-02T15:04:05-07:00") {
		return false
	}
	tz := value[len(value)-len("-07:00"):]
	return (tz[0] == '+' || tz[0] == '-') && tz[3] == ':'
}

// NewMaintenancePlan validates and copies configuration. Disabled plans resolve
// to no maintenance decision, including for configured windows.
func NewMaintenancePlan(config MaintenanceConfig) (*MaintenancePlan, error) {
	plan := &MaintenancePlan{}
	if !config.Enabled {
		return plan, nil
	}
	if len(config.Windows) == 0 || len(config.Windows) > maxMaintenanceWindows {
		return nil, fmt.Errorf("enabled maintenance requires 1 to %d windows", maxMaintenanceWindows)
	}
	plan.enabled = true
	plan.windows = make([]MaintenanceWindow, len(config.Windows))
	ids := make(map[string]struct{}, len(config.Windows))
	for i, window := range config.Windows {
		if !validMaintenanceIdentity(window.ID, maxMaintenanceWindowID) {
			return nil, fmt.Errorf("maintenance window %d has an invalid ID", i)
		}
		if _, exists := ids[window.ID]; exists {
			return nil, fmt.Errorf("duplicate maintenance window ID %q", window.ID)
		}
		ids[window.ID] = struct{}{}
		if !validMaintenanceTime(window.Start) || !validMaintenanceTime(window.End) {
			return nil, fmt.Errorf("maintenance window %q requires explicit time zones", window.ID)
		}
		if !window.End.After(window.Start) {
			return nil, fmt.Errorf("maintenance window %q end must be after start", window.ID)
		}
		if window.End.Sub(window.Start) > maxMaintenanceWindowDuration {
			return nil, fmt.Errorf("maintenance window %q exceeds the maximum duration of 31 days", window.ID)
		}
		if window.Action != MaintenanceSuppressNotifications && window.Action != MaintenancePauseMeasurements {
			return nil, fmt.Errorf("maintenance window %q has an invalid action", window.ID)
		}
		if err := validateMaintenanceScope(window.Targets); err != nil {
			return nil, fmt.Errorf("maintenance window %q targets: %w", window.ID, err)
		}
		if err := validateMaintenanceScope(window.Senders); err != nil {
			return nil, fmt.Errorf("maintenance window %q senders: %w", window.ID, err)
		}
		window.Targets = append([]string(nil), window.Targets...)
		window.Senders = append([]string(nil), window.Senders...)
		plan.windows[i] = window
	}
	sort.Slice(plan.windows, func(i, j int) bool {
		if plan.windows[i].Start.Equal(plan.windows[j].Start) {
			return plan.windows[i].ID < plan.windows[j].ID
		}
		return plan.windows[i].Start.Before(plan.windows[j].Start)
	})
	return plan, nil
}

func validMaintenanceTime(value time.Time) bool {
	return !value.IsZero() && value.Location() != nil && value.Location() != time.Local
}

func validMaintenanceIdentity(value string, limit int) bool {
	return value != "" && len(value) <= limit && utf8.ValidString(value) &&
		strings.TrimSpace(value) == value && strings.IndexFunc(value, unicode.IsControl) < 0
}

func validateMaintenanceScope(values []string) error {
	if len(values) > maxMaintenanceScopeValues {
		return errors.New("too many scope values")
	}
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if !validMaintenanceIdentity(value, maxMaintenanceScopeValue) {
			return errors.New("invalid scope value")
		}
		if _, exists := seen[value]; exists {
			return fmt.Errorf("duplicate scope value %q", value)
		}
		seen[value] = struct{}{}
	}
	return nil
}

// DecisionAt reports active actions for an exact target/sender assignment at
// the supplied instant. End is exclusive. A blank selector list is a wildcard;
// a scoped sender never matches an empty sender identity.
func (plan *MaintenancePlan) DecisionAt(target, sender string, at time.Time) MaintenanceDecision {
	if plan == nil || !plan.enabled || target == "" || at.IsZero() {
		return MaintenanceDecision{}
	}
	decision := MaintenanceDecision{}
	for _, window := range plan.windows {
		if at.Before(window.Start) || !at.Before(window.End) ||
			!maintenanceScopeMatches(window.Targets, target) ||
			!maintenanceScopeMatches(window.Senders, sender) {
			continue
		}
		decision.ActiveWindows = append(decision.ActiveWindows, window.ID)
		switch window.Action {
		case MaintenanceSuppressNotifications:
			decision.SuppressNotifications = true
		case MaintenancePauseMeasurements:
			decision.PauseMeasurements = true
		}
		if reconciliation, ok := window.Action.ReconcileAfterWindow(); ok {
			decision.Reconciliation = appendReconciliation(decision.Reconciliation, reconciliation)
		}
	}
	return decision
}

// NextBoundaryAfter returns the next matching window start or end after at.
func (plan *MaintenancePlan) NextBoundaryAfter(target, sender string, at time.Time) (time.Time, bool) {
	var next time.Time
	if plan == nil || !plan.enabled {
		return next, false
	}
	for _, window := range plan.windows {
		if !maintenanceScopeMatches(window.Targets, target) || !maintenanceScopeMatches(window.Senders, sender) {
			continue
		}
		for _, boundary := range []time.Time{window.Start, window.End} {
			if boundary.After(at) && (next.IsZero() || boundary.Before(next)) {
				next = boundary
			}
		}
	}
	return next, !next.IsZero()
}

func appendReconciliation(values []MaintenanceReconciliation, value MaintenanceReconciliation) []MaintenanceReconciliation {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func maintenanceScopeMatches(scope []string, value string) bool {
	if len(scope) == 0 {
		return true
	}
	for _, candidate := range scope {
		if candidate == value {
			return true
		}
	}
	return false
}
