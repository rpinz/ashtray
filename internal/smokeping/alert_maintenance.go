package smokeping

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

var errMaintenanceDeliveryDeferred = errors.New("notification deferred by maintenance")

// ValidateMaintenanceAlertConfig accepts one bounded numeric loss or RTT edge
// detector with bounded command, email and HTTPS webhook recipients.
func ValidateMaintenanceAlertConfig(cfg AlertOutputConfig) error {
	if len(cfg.Target.Alerts) != 1 || cfg.CertificateWatch != nil || cfg.IncidentTransitions != nil {
		return errors.New("maintenance suppression requires one edge detector without an independent watcher")
	}
	name := cfg.Target.Alerts[0]
	alert, ok := cfg.Alerts[name]
	if !ok || (alert.Type != "loss" && alert.Type != "rtt") || !alert.EdgeTrigger || alert.Priority != 0 ||
		alert.Matcher != nil || alert.Pattern.Length() == 0 {
		return fmt.Errorf("maintenance suppression alert %q requires a numeric loss or RTT edge detector without priority", name)
	}
	for _, segment := range alert.Pattern.segments {
		for _, term := range segment {
			if term.special != "" {
				return fmt.Errorf("maintenance suppression alert %q requires a numeric loss or RTT edge detector without priority", name)
			}
		}
	}
	commands, emails := 0, 0
	for _, recipients := range [][]AlertRecipient{cfg.Recipients, cfg.Target.Recipients, alert.Recipients} {
		if len(recipients) > 100 {
			return errors.New("maintenance suppression allows at most 100 recipients per configuration scope")
		}
		for _, recipient := range recipients {
			switch {
			case recipient.Email != "" && recipient.Command == "" && validEmail(recipient.Email):
				emails++
			case filepath.IsAbs(recipient.Command) && recipient.Email == "" && !strings.ContainsAny(recipient.Command, " \t\r\n\x00"):
				commands++
			default:
				return errors.New("invalid maintenance alert recipient")
			}
		}
	}
	if emails != 0 && !validEmail(cfg.From) {
		return errors.New("maintenance email recipients require a valid from address")
	}
	if emails != 0 && cfg.Sendmail != "" && !filepath.IsAbs(cfg.Sendmail) {
		return errors.New("maintenance email delivery requires an absolute sendmail path")
	}
	count := commands + len(cfg.Webhooks)
	if emails != 0 {
		count++
	}
	if count == 0 || count > alertQueueLimit {
		return errors.New("maintenance suppression requires a bounded nonempty notification fanout")
	}
	return validateAlertWebhooks(cfg.Webhooks)
}

type maintenanceAlertState struct {
	Known  bool `json:"known"`
	Active bool `json:"active"`
	Queued bool `json:"queued"`
}

type maintenanceReceiverKey struct{ sender, target string }

// WithReceiverAlertFreshness returns a plan copy with the receiver's effective
// measurement-age threshold for one explicitly selected sender and target.
func (plan *MaintenancePlan) WithReceiverAlertFreshness(sender, target string, freshness *SenderFreshness) (*MaintenancePlan, error) {
	if plan == nil || !plan.enabled || sender == "" || target == "" || freshness == nil || freshness.threshold <= 0 {
		return nil, errors.New("receiver maintenance requires a valid sender freshness threshold")
	}
	matched := false
	for _, window := range plan.windows {
		if window.Action == MaintenanceSuppressNotifications &&
			len(window.Targets) != 0 && len(window.Senders) != 0 &&
			maintenanceScopeMatches(window.Targets, target) && maintenanceScopeMatches(window.Senders, sender) {
			matched = true
			break
		}
	}
	if !matched {
		return nil, errors.New("receiver freshness threshold requires an explicitly selected sender and target")
	}
	copy := *plan
	copy.receiverFreshness = make(map[maintenanceReceiverKey]time.Duration, len(plan.receiverFreshness)+1)
	for key, threshold := range plan.receiverFreshness {
		copy.receiverFreshness[key] = threshold
	}
	copy.receiverFreshness[maintenanceReceiverKey{sender: sender, target: target}] = freshness.threshold
	return &copy, nil
}

func (o *AlertOutput) maintenanceRemoteClearFresh(state *alertState, now time.Time) bool {
	if o.config.LocalMaintenance {
		return true
	}
	threshold := o.config.Maintenance.receiverFreshness[maintenanceReceiverKey{
		sender: o.config.Sender, target: o.config.Target.Path,
	}]
	if threshold <= 0 || state.Last <= 0 || now.IsZero() {
		return false
	}
	sample := time.Unix(state.Last, 0)
	return !sample.After(now) && now.Sub(sample) < threshold
}

// A gap can inspect multiple candidate samples. Require the whole maximum
// history to be known, even where one particular match needs fewer samples.
func maintenancePatternKnown(pattern Pattern, values []AlertValue) bool {
	n := pattern.Length()
	if n == 0 || len(values) < n {
		return false
	}
	for _, value := range values[len(values)-n:] {
		if value.Unknown || value.Startup {
			return false
		}
	}
	return true
}

func maintenanceDetectorValues(alert Alert, loss, rtt []AlertValue) []AlertValue {
	if alert.Type == "rtt" {
		return rtt
	}
	return loss
}

func (o *AlertOutput) maintenanceSuppressed(now time.Time) bool {
	return o.config.Maintenance != nil &&
		o.config.Maintenance.DecisionAt(o.config.Target.Path, o.config.Sender, now).SuppressNotifications
}

// reconcileMaintenance mutates only a detached state, before its atomic save.
func (o *AlertOutput) reconcileMaintenance(state *alertState, now time.Time) error {
	m := state.Maintenance
	if m == nil || o.maintenanceSuppressed(now) || !m.Known || m.Active == m.Queued {
		return nil
	}
	if !m.Active && !o.maintenanceRemoteClearFresh(state, now) {
		return nil
	}
	name := o.config.Target.Alerts[0]
	alert := o.config.Alerts[name]
	kind := "cleared"
	if m.Active {
		kind = "raised"
	}
	timestamp := float64(state.Last)
	var sequence int64
	if o.config.LocalMaintenance {
		timestamp, sequence = state.LocalTimestamp, state.Last
	}
	fanout := o.buildAlertJobs(name, alert, m.Active, timestamp, sequence, state.Loss, state.RTT, now)
	if len(state.Jobs) > alertQueueLimit-len(fanout) {
		return errors.New("alert notification queue is full")
	}
	for index := range fanout {
		fanout[index].Maintenance = &maintenanceJob{
			Index: index, Count: len(fanout), State: kind, Sequence: state.Last, Timestamp: timestamp,
		}
		hash, err := maintenancePayloadHash(fanout[index])
		if err != nil {
			return err
		}
		fanout[index].Maintenance.PayloadHash = hash
	}
	state.Jobs = append(append([]alertJob(nil), state.Jobs...), fanout...)
	m.Queued = m.Active
	return nil
}

func (o *AlertOutput) reconcileMaintenanceAt() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	d := o.durable
	if d.err != nil {
		return d.err
	}
	state := d.state
	copy := *state.Maintenance
	state.Maintenance = &copy
	if err := o.reconcileMaintenance(&state, o.maintenanceNow()); err != nil {
		return err
	}
	if copy.Queued == d.state.Maintenance.Queued {
		return nil
	}
	if err := o.saveState(state); err != nil {
		if errors.Is(err, errAlertStateLimit) {
			return err
		}
		d.err = fmt.Errorf("persist maintenance reconciliation (restart required): %w", err)
		return d.err
	}
	d.state = state
	return nil
}
