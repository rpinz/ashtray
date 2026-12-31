package smokeping

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
)

// AlertOutputConfig binds detectors and command recipients to one target.
type AlertOutputConfig struct {
	Target Target
	Alerts map[string]Alert
	// CertificateWatch enables an independent, durable certificate alert state.
	CertificateWatch *CertificateWatchTarget
	Recipients       []AlertRecipient
	From             string
	Sendmail         string
	MailHosts        []string
	MailUser         string
	MailPass         string
	Sender           string
	// Webhooks are optional HTTPS notification destinations.
	Webhooks []AlertWebhookConfig
	// StateFile enables durable evaluation; delivery requires RunDelivery.
	StateFile string
	// LocalMaintenance selects the separate local checkpoint and sample cursor.
	LocalMaintenance bool
	// Maintenance enables constrained durable suppression.
	Maintenance *MaintenancePlan
	// IncidentTransitions observes local aggregate detector edges without blocking.
	IncidentTransitions *IncidentTransitionSink
}

// AlertOutput tracks detector state separately for a target.
type AlertOutput struct {
	ctx              context.Context
	config           AlertOutputConfig
	mu               sync.Mutex
	loss, rtt        []AlertValue
	previous         map[string]bool
	maximum          int
	durable          *alertDurable
	pending          []alertJob
	logs             []string
	webhookTransport http.RoundTripper
	maintenanceNow   func() time.Time
}

// NewAlertOutput validates notification executables before starting probes.
func NewAlertOutput(ctx context.Context, cfg AlertOutputConfig) (*AlertOutput, error) {
	if cfg.Maintenance != nil {
		cfg.Recipients = append([]AlertRecipient(nil), cfg.Recipients...)
		cfg.Target.Recipients = append([]AlertRecipient(nil), cfg.Target.Recipients...)
		cfg.Target.Alerts = append([]string(nil), cfg.Target.Alerts...)
		cfg.MailHosts = append([]string(nil), cfg.MailHosts...)
		alerts := make(map[string]Alert, len(cfg.Alerts))
		for name, alert := range cfg.Alerts {
			alert.Recipients = append([]AlertRecipient(nil), alert.Recipients...)
			alerts[name] = alert
		}
		cfg.Alerts = alerts
		if err := ValidateMaintenanceAlertConfig(cfg); err != nil {
			return nil, err
		}
		if cfg.StateFile == "" || (cfg.Sender == "" && !cfg.LocalMaintenance) ||
			(cfg.Sender != "" && cfg.LocalMaintenance) {
			return nil, errors.New("maintenance suppression requires a durable local or remote identity")
		}
		matched := false
		for _, window := range cfg.Maintenance.windows {
			if window.Action != MaintenanceSuppressNotifications || len(window.Targets) != 1 ||
				(cfg.LocalMaintenance && len(window.Senders) != 0) ||
				(!cfg.LocalMaintenance && len(window.Senders) == 0) {
				return nil, errors.New("maintenance alert requires explicitly scoped notification suppression windows")
			}
			matched = matched || window.Targets[0] == cfg.Target.Path &&
				(cfg.LocalMaintenance || maintenanceScopeMatches(window.Senders, cfg.Sender))
		}
		if !cfg.Maintenance.enabled || !matched {
			return nil, errors.New("maintenance alert requires a matching enabled schedule")
		}
		if cfg.LocalMaintenance && cfg.Maintenance == nil {
			return nil, errors.New("local durable alerts require their maintenance schedule")
		}
	}
	if sink := cfg.IncidentTransitions; sink != nil &&
		(cfg.Sender != "" || cfg.StateFile != "" || sink.Events == nil || sink.Generation == nil) {
		return nil, errors.New("incident transition observer requires a local non-durable alert output")
	}
	cfg.Webhooks = append([]AlertWebhookConfig(nil), cfg.Webhooks...)
	if err := validateAlertWebhooks(cfg.Webhooks); err != nil {
		return nil, err
	}
	if (cfg.MailUser == "") != (cfg.MailPass == "") || (cfg.MailUser != "" && len(cfg.MailHosts) == 0) ||
		strings.ContainsAny(cfg.MailUser+cfg.MailPass, "\x00\r\n") {
		return nil, errors.New("SMTP authentication requires mailhost, mailuser and mailpass without control characters")
	}
	if len(cfg.MailHosts) > 0 {
		hosts, err := parseMailHosts(strings.Join(cfg.MailHosts, ","))
		if err != nil {
			return nil, err
		}
		cfg.MailHosts = hosts
	}
	output := &AlertOutput{ctx: ctx, config: cfg, previous: make(map[string]bool), maintenanceNow: time.Now,
		loss: []AlertValue{{Startup: true}}, rtt: []AlertValue{{Startup: true}}}
	for _, name := range cfg.Target.Alerts {
		alert, ok := cfg.Alerts[name]
		length := alert.Pattern.Length()
		if alert.Matcher != nil {
			length = alert.Matcher.Length()
		}
		if !ok || length == 0 {
			return nil, fmt.Errorf("invalid alert %q", name)
		}
		if length > output.maximum {
			output.maximum = length
		}
		recipients := append(append(append([]AlertRecipient(nil), cfg.Recipients...), cfg.Target.Recipients...), alert.Recipients...)
		for _, recipient := range recipients {
			command := recipient.Command
			if recipient.Email != "" {
				if !validEmail(recipient.Email) || !validEmail(cfg.From) {
					return nil, fmt.Errorf("alert %q has an invalid email address", name)
				}
				if len(cfg.MailHosts) > 0 {
					continue
				}
				command = cfg.Sendmail
				if command == "" {
					command = "/usr/lib/sendmail"
				}
			}
			if command == "" {
				return nil, fmt.Errorf("alert %q has an invalid recipient", name)
			}
			if _, err := exec.LookPath(command); err != nil {
				return nil, fmt.Errorf("alert %q command %q: %w", name, command, err)
			}
		}
	}
	if output.maximum == 0 {
		return nil, errors.New("alert output has no detectors")
	}
	cfg.Target.Alerts = append([]string(nil), cfg.Target.Alerts...)
	sort.SliceStable(cfg.Target.Alerts, func(i, j int) bool {
		return cfg.Alerts[cfg.Target.Alerts[i]].Priority < cfg.Alerts[cfg.Target.Alerts[j]].Priority
	})
	output.config = cfg
	if cfg.StateFile != "" {
		if err := output.openState(); err != nil {
			return nil, err
		}
	}
	return output, nil
}

func alertHistory(values []AlertValue, suffix string) string {
	result := make([]string, len(values))
	for i, value := range values {
		switch {
		case value.Startup:
			result[i] = "S"
		case value.Unknown:
			result[i] = "U"
		default:
			result[i] = fmt.Sprintf("%.0f%s", value.Value, suffix)
		}
	}
	return strings.Join(result, ", ")
}

// Emit evaluates each configured detector and executes command recipients.
func (o *AlertOutput) Emit(msg message.Message) error {
	if o.durable != nil {
		return o.emitDurable(msg)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.evaluate(msg)
}

func (o *AlertOutput) evaluate(msg message.Message) error {
	if msg.Type != "fping" {
		return errors.New("SmokePing alerts require an fping message")
	}
	var notificationErr error
	for _, row := range msg.Data {
		if row == nil {
			continue
		}
		if row["host"] != o.config.Target.Host {
			return errors.New("SmokePing alert target does not match probe host")
		}
		loss := AlertValue{Unknown: true}
		if raw, ok := row["loss"]; ok {
			value, err := message.Number(raw)
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 1 {
				return errors.New("invalid SmokePing alert loss")
			}
			loss = AlertValue{Value: value * 100}
		} else if o.config.Sender == "" && !o.config.LocalMaintenance {
			return errors.New("invalid SmokePing alert loss")
		}
		rtt := AlertValue{Unknown: true}
		if raw, ok := row["median"]; ok {
			value, err := message.Number(raw)
			rtt.Value = value
			if err != nil || math.IsNaN(rtt.Value) || math.IsInf(rtt.Value, 0) || rtt.Value < 0 {
				return errors.New("invalid SmokePing alert median")
			}
			rtt.Unknown = false
		} else if o.config.Sender == "" && !loss.Unknown && loss.Value != 100 {
			return errors.New("SmokePing alert median missing for successful replies")
		}
		o.loss = append(o.loss, loss)
		o.rtt = append(o.rtt, rtt)
		if len(o.loss) > o.maximum {
			o.loss, o.rtt = o.loss[1:], o.rtt[1:]
		}
		before := false
		for _, matched := range o.previous {
			before = before || matched
		}
		type matchState struct{ previous, match bool }
		evaluateMatch := func(name string, previousStates map[string]bool) matchState {
			alert := o.config.Alerts[name]
			values := o.rtt
			if alert.Type == "loss" {
				values = o.loss
			}
			previous := previousStates[name]
			match := alert.Pattern.Match(values)
			if alert.Matcher != nil {
				match = alert.Matcher.Match(o.loss, o.rtt, previous)
			}
			previousStates[name] = match
			return matchState{previous: previous, match: match}
		}
		states := o.previous
		if o.config.IncidentTransitions != nil {
			states = make(map[string]bool, len(o.previous))
			for name, matched := range o.previous {
				states[name] = matched
			}
		}
		priorityDone := false
		for _, name := range o.config.Target.Alerts {
			alert := o.config.Alerts[name]
			detector := evaluateMatch(name, states)
			previous, match := detector.previous, detector.match
			if o.config.IncidentTransitions != nil && previous != match {
				o.config.IncidentTransitions.Generation.Add(1)
			}
			if (!alert.EdgeTrigger && !match) || (alert.EdgeTrigger && match == previous) {
				continue
			}
			if alert.Priority != 0 && priorityDone {
				continue
			}
			if alert.Priority != 0 {
				priorityDone = true
			}
			what := "is active"
			if alert.EdgeTrigger {
				what = "was cleared"
				if match {
					what = "was raised"
				}
			}
			path := strings.ReplaceAll(o.config.Target.Path, "/", ".")
			if o.config.Sender != "" {
				path += " [from " + o.config.Sender + "]"
			}
			lossText := "loss: " + alertHistory(o.loss, "%")
			rttText := "rtt: " + alertHistory(o.rtt, "ms")
			text := fmt.Sprintf("alert %q %s for %s: %s; %s; %s", name, what, path, lossText, rttText, alert.Comment)
			if o.config.StateFile != "" {
				o.logs = append(o.logs, text)
			} else {
				logging.Printf("ashtray.smokeping.alerts", "INFO", "%s", text)
			}
			o.visitAlertJobs(name, alert, match, msg.TS, 0, o.loss, o.rtt, time.Now, func(job alertJob) {
				if err := o.notify(job); err != nil {
					notificationErr = errors.Join(notificationErr, err)
				}
			})
		}
		if o.config.IncidentTransitions != nil {
			o.commitIncidentMatches(before, states)
		}
	}
	return notificationErr
}

// buildAlertJobs constructs the same ordered recipients for ordinary and
// maintenance transitions. The caller decides when to commit or deliver them.
func (o *AlertOutput) buildAlertJobs(name string, alert Alert, match bool, timestamp float64, sequence int64, loss, rtt []AlertValue, now time.Time) []alertJob {
	var jobs []alertJob
	o.visitAlertJobs(name, alert, match, timestamp, sequence, loss, rtt, func() time.Time { return now }, func(job alertJob) {
		jobs = append(jobs, job)
	})
	return jobs
}

func (o *AlertOutput) visitAlertJobs(name string, alert Alert, match bool, timestamp float64, sequence int64, loss, rtt []AlertValue, now func() time.Time, emit func(alertJob)) {
	what, state := "is active", "active"
	if alert.EdgeTrigger {
		what, state = "was cleared", "cleared"
		if match {
			what, state = "was raised", "raised"
		}
	}
	path := strings.ReplaceAll(o.config.Target.Path, "/", ".")
	if o.config.Sender != "" {
		path += " [from " + o.config.Sender + "]"
	}
	lossText, rttText := "loss: "+alertHistory(loss, "%"), "rtt: "+alertHistory(rtt, "ms")
	recipients := append(append(append([]AlertRecipient(nil), o.config.Recipients...), o.config.Target.Recipients...), alert.Recipients...)
	var emails []string
	for _, recipient := range recipients {
		if recipient.Email != "" {
			emails = append(emails, recipient.Email)
			continue
		}
		args := []string{name, path, lossText, rttText, o.config.Target.Host}
		if alert.EdgeTrigger {
			if match {
				args = append(args, "1")
			} else {
				args = append(args, "0")
			}
		}
		emit(alertJob{Name: name, Command: recipient.Command, Args: args})
	}
	if len(emails) != 0 {
		to := strings.Join(emails, ",")
		body := fmt.Sprintf("To: %s\nFrom: %s\nDate: %s\nSubject: [SmokeAlert] %s %s on %s\n\nAlert %q %s for %s\n\nPattern\n-------\n%s\n\nData (old --> now)\n------------------\n%s\n%s\n\nComment\n-------\n%s\n",
			to, o.config.From, now().Format(time.RFC1123Z), name, what, path, name, what, path, alert.PatternText, lossText, rttText, alert.Comment)
		emit(alertJob{Name: name, Emails: emails, Body: body})
	}
	for index := range o.config.Webhooks {
		emit(alertJob{Name: name, Webhook: &alertWebhookJob{Index: index, Event: AlertWebhookEvent{
			Alert: name, State: state, Target: o.config.Target.Path, Host: o.config.Target.Host,
			Sender: o.config.Sender, Timestamp: timestamp, Sequence: sequence,
			Loss: append([]AlertValue(nil), loss...), RTT: append([]AlertValue(nil), rtt...), Comment: alert.Comment,
		}}})
	}
}

func (o *AlertOutput) notify(job alertJob) error {
	if o.config.StateFile != "" {
		o.pending = append(o.pending, job)
		return nil
	}
	return o.deliver(job)
}

func (o *AlertOutput) deliver(job alertJob) error {
	if o.config.Maintenance != nil && o.maintenanceSuppressed(o.maintenanceNow()) {
		return errMaintenanceDeliveryDeferred
	}
	if job.Webhook != nil {
		return o.deliverWebhook(job.Webhook)
	}
	if len(job.Emails) != 0 {
		return o.sendMail(job.Name, job.Emails, job.Body)
	}
	return o.runCommand(job.Name, job.Command, job.Args, "")
}

func (o *AlertOutput) runCommand(name, command string, args []string, input string) error {
	ctx, cancel := context.WithTimeout(o.ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fmt.Errorf("alert %q command %q failed: %w", name, command, err)
	}
	return nil
}
