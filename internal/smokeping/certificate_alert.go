package smokeping

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
)

const (
	certificateWarningStateKey = "$certificate-watch-warning"
	certificateErrorStateKey   = "$certificate-watch-error"
)

// EmitCertificate records one certificate observation independently of SmokePing
// probe detectors and durably queues any raise or recovery notifications.
func (o *AlertOutput) EmitCertificate(result CertificateWatchResult, at time.Time) error {
	if o.config.CertificateWatch == nil || o.durable == nil {
		return errors.New("certificate alerts require configured durable state")
	}
	if at.IsZero() {
		at = time.Now()
	}
	if result.State != "healthy" && result.State != "warning" && result.State != "error" {
		return errors.New("invalid certificate alert state")
	}
	if result.State == "error" {
		if result.Err == nil {
			return errors.New("certificate error state requires a check error")
		}
	} else if result.Err != nil || result.ExpiresAt.IsZero() || result.Remaining <= 0 {
		return errors.New("valid certificate state requires an expiry and no error")
	}
	if result.State != "error" && (math.IsNaN(result.Remaining.Seconds()) || math.IsInf(result.Remaining.Seconds(), 0)) {
		return errors.New("invalid certificate remaining lifetime")
	}

	o.mu.Lock()
	defer o.mu.Unlock()
	d := o.durable
	if d.err != nil {
		return d.err
	}
	warning, warningKnown := o.previous[certificateWarningStateKey]
	failed, failedKnown := o.previous[certificateErrorStateKey]
	if warningKnown != failedKnown || (warning && failed) {
		return errors.New("invalid in-memory certificate alert state")
	}
	known := warningKnown && failedKnown
	previous := "healthy"
	if failed {
		previous = "error"
	} else if warning {
		previous = "warning"
	}
	if known && previous == result.State {
		return nil
	}

	nextPrevious := make(map[string]bool, len(o.previous)+2)
	for name, value := range o.previous {
		nextPrevious[name] = value
	}
	nextPrevious[certificateWarningStateKey] = result.State == "warning"
	nextPrevious[certificateErrorStateKey] = result.State == "error"

	var jobs []alertJob
	if result.State != "healthy" {
		jobs = o.certificateRaiseJobs(result, at)
	} else if known && previous != "healthy" {
		jobs = o.certificateClearJobs(result, at)
	}
	state := d.state
	state.Previous = nextPrevious
	state.Jobs = append(append([]alertJob(nil), state.Jobs...), jobs...)
	if len(state.Jobs) > alertQueueLimit {
		o.wakeDelivery()
		return errors.New("alert notification queue is full")
	}
	if err := o.saveState(state); err != nil {
		if errors.Is(err, errAlertStateLimit) {
			o.wakeDelivery()
			return err
		}
		d.err = fmt.Errorf("persist certificate alert state (restart required): %w", err)
		return d.err
	}
	d.state = state
	o.previous = state.Previous
	o.wakeDelivery()
	if result.State == "healthy" && known && previous != "healthy" {
		logging.Printf("ashtray.smokeping.alerts", "INFO", "certificate alert recovered for %s", o.certificatePath())
	} else if result.State != "healthy" {
		logging.Printf("ashtray.smokeping.alerts", "INFO", "certificate alert %s for %s", result.State, o.certificatePath())
	}
	return nil
}

func (o *AlertOutput) certificatePath() string {
	path := strings.ReplaceAll(o.config.Target.Path, "/", ".")
	if o.config.Sender != "" {
		path += " [from " + o.config.Sender + "]"
	}
	return path
}

func (o *AlertOutput) certificateDetails(result CertificateWatchResult) string {
	if result.State == "error" {
		return fmt.Sprintf("TLS connection or certificate verification failed for %s", o.config.Target.Host)
	}
	return fmt.Sprintf("TLS certificate status: %s; expires: %s; remaining: %s",
		result.State, result.ExpiresAt.UTC().Format(time.RFC3339), result.Remaining.Round(time.Second))
}

func (o *AlertOutput) certificateRaiseJobs(result CertificateWatchResult, at time.Time) []alertJob {
	return o.certificateJobs(result, at, "raised")
}

func (o *AlertOutput) certificateClearJobs(result CertificateWatchResult, at time.Time) []alertJob {
	return o.certificateJobs(result, at, "cleared")
}

func (o *AlertOutput) certificateJobs(result CertificateWatchResult, at time.Time, edge string) []alertJob {
	path := o.certificatePath()
	details := o.certificateDetails(result)
	edgeValue := "1"
	what := "was raised"
	if edge == "cleared" {
		edgeValue = "0"
		what = "was cleared"
	}
	name := "certificate"
	args := []string{name, path, "status: " + result.State, details, o.config.Target.Host, edgeValue}
	var jobs []alertJob

	recipientSet := make(map[AlertRecipient]bool)
	for _, recipient := range append(append([]AlertRecipient(nil), o.config.Recipients...), o.config.Target.Recipients...) {
		recipientSet[recipient] = true
	}
	for _, alertName := range o.config.Target.Alerts {
		for _, recipient := range o.config.Alerts[alertName].Recipients {
			recipientSet[recipient] = true
		}
	}
	recipients := make([]AlertRecipient, 0, len(recipientSet))
	for recipient := range recipientSet {
		recipients = append(recipients, recipient)
	}
	sort.Slice(recipients, func(i, j int) bool {
		return recipients[i].Email+"\x00"+recipients[i].Command < recipients[j].Email+"\x00"+recipients[j].Command
	})
	var emails []string
	for _, recipient := range recipients {
		if recipient.Email != "" {
			emails = append(emails, recipient.Email)
		} else if recipient.Command != "" {
			jobs = append(jobs, alertJob{Name: name, Command: recipient.Command, Args: append([]string(nil), args...)})
		}
	}
	if len(emails) != 0 {
		to := strings.Join(emails, ",")
		body := fmt.Sprintf("To: %s\nFrom: %s\nDate: %s\nSubject: [SmokeAlert] certificate %s on %s\n\nCertificate alert %s for %s\nHost: %s\n%s\n",
			to, o.config.From, at.Format(time.RFC1123Z), what, path, what, path, o.config.Target.Host, details)
		jobs = append(jobs, alertJob{Name: name, Emails: emails, Body: body})
	}
	for index := range o.config.Webhooks {
		jobs = append(jobs, alertJob{Name: name, Webhook: &alertWebhookJob{Index: index, Event: AlertWebhookEvent{
			Alert: name, State: edge, Target: o.config.Target.Path, Host: o.config.Target.Host,
			Sender: o.config.Sender, Timestamp: float64(at.UnixNano()) / float64(time.Second),
			Comment: details,
		}}})
	}
	return jobs
}
