package smokeping

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const senderSilenceAlert = "sender-silence"

// SenderFreshnessAlertConfig specifies destinations for one sender/target
// assignment. StateFile must be dedicated to this assignment and component.
// Target is the exact configured target path, not its probe host.
type SenderFreshnessAlertConfig struct {
	Sender     string
	Target     string
	Recipients []AlertRecipient
	From       string
	Sendmail   string
	MailHosts  []string
	MailUser   string
	MailPass   string
	Webhooks   []AlertWebhookConfig
	StateFile  string
}

// SenderFreshnessAlertStateFile returns a traversal-free path unique to a
// sender/target assignment. Legacy sender-only state is not imported; drain or
// explicitly archive it before switching to assignment-specific paths.
func SenderFreshnessAlertStateFile(runtimeDir, sender, target string) string {
	key := sha256.Sum256([]byte(strconv.Itoa(len(sender)) + ":" + sender + target))
	return filepath.Join(runtimeDir, "ashtray-smokeping-sender-freshness", hex.EncodeToString(key[:])+".json")
}

// SenderFreshnessAlert persists assignment silence edges and queues deliveries
// separately from target health alerts. Only one instance may own a state file
// at a time, and each assignment requires its own freshness tracker.
type SenderFreshnessAlert struct {
	tracker *SenderFreshness
	output  *AlertOutput
	lastNow int64 // wall-clock nanoseconds, protected by output.mu
}

// NewSenderFreshnessAlert performs no delivery. At least one explicitly
// configured destination and an absolute durable state path are required.
// Call Check periodically; silence is detected at the first check at or after
// three tracker intervals without a recent sample, including after startup
// grace. Restarting the tracker starts a new grace period, while persisted
// silence and pending jobs survive. Unknown never clears a persisted silence;
// only an accepted fresh measurement can do so. The caller must report Check
// and Err failures and run RunDelivery to deliver queued notifications.
func NewSenderFreshnessAlert(ctx context.Context, tracker *SenderFreshness, cfg SenderFreshnessAlertConfig) (*SenderFreshnessAlert, error) {
	if ctx == nil || tracker == nil || !validFreshnessIdentity(cfg.Sender, 256) ||
		!validFreshnessIdentity(cfg.Target, 1024) || cfg.StateFile == "" {
		return nil, errors.New("sender freshness alert requires a tracker, sender, target and durable state path")
	}
	if len(cfg.Recipients) > 64 || len(cfg.Recipients)+len(cfg.Webhooks) == 0 {
		return nil, errors.New("sender freshness alert requires configured destinations (at most 64 recipients)")
	}
	if err := validateAlertWebhooks(cfg.Webhooks); err != nil {
		return nil, err
	}
	if (cfg.MailUser == "") != (cfg.MailPass == "") || (cfg.MailUser != "" && len(cfg.MailHosts) == 0) ||
		strings.ContainsAny(cfg.MailUser+cfg.MailPass, "\x00\r\n") {
		return nil, errors.New("SMTP authentication requires mailhost, mailuser and mailpass without control characters")
	}
	var hosts []string
	if len(cfg.MailHosts) != 0 {
		var err error
		hosts, err = parseMailHosts(strings.Join(cfg.MailHosts, ","))
		if err != nil {
			return nil, err
		}
	}
	for _, recipient := range cfg.Recipients {
		if (recipient.Email == "") == (recipient.Command == "") {
			return nil, errors.New("invalid sender freshness alert recipient")
		}
		command := recipient.Command
		if recipient.Email != "" {
			if !validEmail(recipient.Email) || !validEmail(cfg.From) {
				return nil, errors.New("invalid sender freshness alert email address")
			}
			if len(hosts) > 0 {
				continue
			}
			command = cfg.Sendmail
			if command == "" {
				command = "/usr/lib/sendmail"
			}
		}
		if _, err := exec.LookPath(command); err != nil {
			return nil, fmt.Errorf("sender freshness alert command %q: %w", command, err)
		}
	}
	// Reuse the alert snapshot and queue machinery with a distinct fingerprint.
	// The startup history is only a storage placeholder; no detector is run.
	out := &AlertOutput{
		ctx: ctx,
		config: AlertOutputConfig{
			Sender: cfg.Sender, StateFile: cfg.StateFile,
			Target: Target{Path: cfg.Target, Alerts: []string{senderSilenceAlert}},
			Alerts: map[string]Alert{senderSilenceAlert: {
				Name: senderSilenceAlert, PatternText: strconv.FormatInt(int64(tracker.threshold), 10),
			}},
			Recipients: append([]AlertRecipient(nil), cfg.Recipients...),
			From:       cfg.From, Sendmail: cfg.Sendmail, MailHosts: hosts, MailUser: cfg.MailUser, MailPass: cfg.MailPass,
			Webhooks: append([]AlertWebhookConfig(nil), cfg.Webhooks...),
		},
		maximum: 1, loss: []AlertValue{{Startup: true}}, rtt: []AlertValue{{Startup: true}},
		previous: make(map[string]bool),
	}
	if err := out.openState(); err != nil {
		return nil, err
	}
	alert := &SenderFreshnessAlert{tracker: tracker, output: out, lastNow: out.durable.state.Last}
	return alert, nil
}

func validFreshnessIdentity(value string, limit int) bool {
	return value != "" && len(value) <= limit && utf8.ValidString(value) && strings.TrimSpace(value) != "" &&
		strings.IndexFunc(value, unicode.IsControl) < 0
}

// Check persists transitions atomically with their delivery jobs. Unknown
// leaves the last edge unchanged; the first stale status raises even if no
// sample was ever observed. Fresh only clears a previously raised silence.
// Times must be nondecreasing, including across restart. In-process checks
// reject regressions; after restart the last persisted edge is the lower bound.
// Errors must be retried by the caller.
func (a *SenderFreshnessAlert) Check(now time.Time) error {
	if now.Before(time.Unix(1, 0)) || now.After(time.Unix(0, int64(^uint64(0)>>1))) {
		return errors.New("invalid sender freshness check time")
	}
	o := a.output
	o.mu.Lock()
	defer o.mu.Unlock()
	d := o.durable
	if d.err != nil {
		return d.err
	}
	stamp := now.UnixNano()
	if stamp < a.lastNow {
		return errors.New("sender freshness check time moved backwards")
	}
	status := a.tracker.Status(now)
	active := d.state.Previous[senderSilenceAlert]
	if status == SenderUnknown || (status == SenderStale) == active {
		a.lastNow = stamp
		o.wakeDelivery()
		return nil
	}
	raised := status == SenderStale
	stateText, verb, flag := "cleared", "recovered", "0"
	if raised {
		stateText, verb, flag = "raised", "is silent", "1"
	}
	sender, target := o.config.Sender, o.config.Target.Path
	jobs := append([]alertJob(nil), d.state.Jobs...)
	var emails []string
	for _, recipient := range o.config.Recipients {
		if recipient.Email != "" {
			emails = append(emails, recipient.Email)
		} else {
			// Commands receive alert name, sender, target and edge (1/0).
			jobs = append(jobs, alertJob{Name: senderSilenceAlert, Command: recipient.Command,
				Args: []string{senderSilenceAlert, sender, target, flag}})
		}
	}
	if len(emails) != 0 {
		body := fmt.Sprintf("To: %s\nFrom: %s\nDate: %s\nSubject: [SmokeAlert] sender %s %s for %s\n\nSender %s %s for target %s.\n",
			strings.Join(emails, ","), o.config.From, now.Format(time.RFC1123Z), sender, verb, target, sender, verb, target)
		jobs = append(jobs, alertJob{Name: senderSilenceAlert, Emails: emails, Body: body})
	}
	for index := range o.config.Webhooks {
		jobs = append(jobs, alertJob{Name: senderSilenceAlert, Webhook: &alertWebhookJob{
			Index: index, Event: AlertWebhookEvent{Alert: senderSilenceAlert, State: stateText,
				Sender: sender, Target: target, Timestamp: float64(now.Unix()) + float64(now.Nanosecond())/1e9},
		}})
	}
	if len(jobs) > alertQueueLimit {
		o.wakeDelivery()
		return errors.New("alert notification queue is full")
	}
	state := d.state
	state.Last = stamp
	state.Previous = map[string]bool{senderSilenceAlert: raised}
	state.Jobs = jobs
	if err := o.saveState(state); err != nil {
		if errors.Is(err, errAlertStateLimit) {
			o.wakeDelivery()
			return err
		}
		d.err = fmt.Errorf("persist sender freshness alert (restart required): %w", err)
		return d.err
	}
	d.state = state
	a.lastNow = stamp
	o.wakeDelivery()
	return nil
}

// RunDelivery retries persisted jobs until ctx is canceled. Delivery is
// at-least-once: a crash after a side effect may result in a duplicate.
// Webhook retries have a stable idempotency key. Command recipients receive
// alert name, sender, target path and edge ("1" raised, "0" cleared).
// Run once per instance.
func (a *SenderFreshnessAlert) RunDelivery(ctx context.Context) {
	a.output.RunDelivery(ctx)
}

// Err reports an uncertain persistence failure, including one encountered
// while checkpointing delivery. Recovery requires reopening the component.
func (a *SenderFreshnessAlert) Err() error {
	a.output.mu.Lock()
	defer a.output.mu.Unlock()
	return a.output.durable.err
}
