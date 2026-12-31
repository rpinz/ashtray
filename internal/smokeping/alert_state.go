package smokeping

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"golang.org/x/sys/unix"
)

const (
	alertQueueLimit = 1024
	alertStateLimit = 8 << 20
)

var errAlertStateLimit = errors.New("alert state exceeds size limit")

type alertJob struct {
	Name, Command, Body string
	Args, Emails        []string
	Webhook             *alertWebhookJob `json:",omitempty"`
	Maintenance         *maintenanceJob  `json:",omitempty"`
}

type maintenanceJob struct {
	Index, Count int
	State        string
	Sequence     int64
	Timestamp    float64
	PayloadHash  string
}

type alertState struct {
	Version        int
	Fingerprint    string
	Last           int64
	LocalTimestamp float64 `json:",omitempty"`
	Loss, RTT      []AlertValue
	Previous       map[string]bool
	Jobs           []alertJob
	Maintenance    *maintenanceAlertState `json:",omitempty"`
}

type alertDurable struct {
	state  alertState
	wake   chan struct{}
	err    error
	worker sync.Mutex
	lock   *os.File
}

// AlertStateFile gives each sender/target a stable, traversal-free private path.
func AlertStateFile(runtimeDir, sender, target string) string {
	key := sha256.Sum256([]byte(sender + "\x00" + target))
	return filepath.Join(runtimeDir, "ashtray-smokeping-alerts", hex.EncodeToString(key[:])+".json")
}

// LocalMaintenanceAlertStateFile is separate from all remote alert identities.
func LocalMaintenanceAlertStateFile(runtimeDir, target string) string {
	return AlertStateFile(filepath.Join(runtimeDir, "ashtray-local-maintenance"), "local", target)
}

func (o *AlertOutput) fingerprint() (string, error) {
	cfg := o.config
	cfg.Alerts = make(map[string]Alert, len(cfg.Target.Alerts))
	for _, name := range cfg.Target.Alerts {
		cfg.Alerts[name] = o.config.Alerts[name]
	}
	data, err := json.Marshal(struct {
		Sender, Path, Host, From, Sendmail, MailUser, MailPass string
		Names, MailHosts                                       []string
		Recipients, TargetRecipients                           []AlertRecipient
		Alerts                                                 map[string]Alert
	}{cfg.Sender, cfg.Target.Path, cfg.Target.Host, cfg.From, cfg.Sendmail, cfg.MailUser, cfg.MailPass,
		cfg.Target.Alerts, cfg.MailHosts, cfg.Recipients, cfg.Target.Recipients, cfg.Alerts})
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, _ = hash.Write(data)
	if cfg.LocalMaintenance {
		fmt.Fprint(hash, "\x00local-maintenance-sequence-v1")
	}
	// Keep the legacy fingerprint byte-for-byte unchanged when disabled.
	if len(cfg.Webhooks) != 0 {
		data, err := json.Marshal(cfg.Webhooks)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(hash, "\x00webhooks:%s", data)
	}
	if cfg.CertificateWatch != nil {
		data, err := json.Marshal(cfg.CertificateWatch)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(hash, "\x00certificate-watch:%s", data)
	}
	// Pattern and Matcher have private fields, so JSON alone omits semantics.
	for _, name := range cfg.Target.Alerts {
		alert := cfg.Alerts[name]
		fmt.Fprintf(hash, "%q:%v:%d:%d:", name, alert.Pattern.gaps, alert.Pattern.minimum, alert.Pattern.maximum)
		for _, segment := range alert.Pattern.segments {
			fmt.Fprint(hash, "[")
			for _, term := range segment {
				fmt.Fprintf(hash, "%q:%#v:", term.special, term.first)
				if term.second != nil {
					fmt.Fprintf(hash, "%#v", *term.second)
				}
				fmt.Fprint(hash, ";")
			}
			fmt.Fprint(hash, "]")
		}
		if alert.Matcher != nil {
			fmt.Fprintf(hash, "%#v", *alert.Matcher)
		}
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (o *AlertOutput) openState() error {
	if (o.config.Sender == "" && o.config.CertificateWatch == nil && !o.config.LocalMaintenance) || !filepath.IsAbs(o.config.StateFile) {
		return errors.New("durable alert state requires a sender and absolute state path")
	}
	dir := filepath.Dir(o.config.StateFile)
	if err := makeAlertDirectory(dir); err != nil {
		return fmt.Errorf("create alert state directory: %w", err)
	}
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open alert state directory: %w", err)
	}
	var stat unix.Stat_t
	err = unix.Fstat(fd, &stat)
	_ = unix.Close(fd)
	if err != nil {
		return err
	}
	if stat.Mode&0077 != 0 || stat.Uid != uint32(os.Geteuid()) {
		return errors.New("alert state directory must be owner-private")
	}
	var lock *os.File
	createdLock := false
	if o.config.Maintenance != nil {
		fd, err := unix.Open(o.config.StateFile+".lock", unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
		createdLock = err == nil
		if errors.Is(err, os.ErrExist) {
			fd, err = unix.Open(o.config.StateFile+".lock", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		}
		if err != nil {
			return fmt.Errorf("open maintenance alert lock: %w", err)
		}
		lock = os.NewFile(uintptr(fd), o.config.StateFile+".lock")
		if err := validateMaintenanceStoreFile(fd); err != nil {
			_ = lock.Close()
			return err
		}
		if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
			_ = lock.Close()
			return fmt.Errorf("maintenance alert state already owned: %w", err)
		}
		defer func() {
			if lock != nil {
				_ = lock.Close()
			}
		}()
	}
	fingerprint, err := o.fingerprint()
	if err != nil {
		return err
	}
	o.durable = &alertDurable{wake: make(chan struct{}, 1), state: alertState{
		Version: 1, Fingerprint: fingerprint, Loss: o.loss, RTT: o.rtt, Previous: o.previous,
	}}
	if lock != nil {
		o.durable.state.Maintenance = &maintenanceAlertState{}
	}
	fd, err = unix.Open(o.config.StateFile, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		if o.config.Maintenance != nil && !createdLock {
			return errors.New("maintenance alert state missing with existing lock; restore or explicitly archive state")
		}
		if err := o.saveState(o.durable.state); err != nil {
			return err
		}
		o.durable.lock, lock = lock, nil
		return nil
	}
	if err != nil {
		return fmt.Errorf("open alert state: %w", err)
	}
	file := os.NewFile(uintptr(fd), o.config.StateFile)
	defer file.Close()
	if err := unix.Fstat(fd, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0077 != 0 || stat.Uid != uint32(os.Geteuid()) {
		return errors.New("alert state must be an owner-private regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, alertStateLimit+1))
	if err != nil {
		return err
	}
	if len(data) > alertStateLimit {
		return errAlertStateLimit
	}
	var state alertState
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return fmt.Errorf("decode alert state: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("trailing alert state data")
	}
	if state.Version != 1 || state.Fingerprint != fingerprint {
		return errors.New("alert state version/configuration mismatch; restore configuration or explicitly archive state")
	}
	if o.config.Maintenance == nil && state.Maintenance != nil {
		return errors.New("maintenance alert state requires the maintenance configuration; restore it or explicitly archive state")
	}
	migrating := o.config.Maintenance != nil && state.Maintenance == nil
	if migrating {
		if state.Last != 0 || len(state.Jobs) != 0 || len(state.Previous) != 0 {
			return errors.New("existing alert state cannot be migrated safely to maintenance; explicitly archive state")
		}
		state.Maintenance = &maintenanceAlertState{}
	}
	if state.Maintenance != nil && state.Maintenance.Active && !state.Maintenance.Known {
		return errors.New("invalid maintenance detector state")
	}
	if state.Last < 0 || len(state.Loss) == 0 || len(state.Loss) > o.maximum ||
		len(state.Loss) != len(state.RTT) || state.Previous == nil || len(state.Jobs) > alertQueueLimit {
		return errors.New("invalid alert detector state")
	}
	if (o.config.LocalMaintenance && (math.IsNaN(state.LocalTimestamp) || math.IsInf(state.LocalTimestamp, 0) ||
		(state.Last == 0 && state.LocalTimestamp != 0) || (state.Last > 0 && state.LocalTimestamp <= 0))) ||
		(!o.config.LocalMaintenance && state.LocalTimestamp != 0) {
		return errors.New("invalid local alert timestamp")
	}
	for _, values := range [][]AlertValue{state.Loss, state.RTT} {
		for _, value := range values {
			if math.IsNaN(value.Value) || math.IsInf(value.Value, 0) || value.Value < 0 || (value.Unknown && value.Startup) {
				return errors.New("invalid alert history")
			}
		}
	}
	for name := range state.Previous {
		if _, ok := o.config.Alerts[name]; !ok {
			if o.config.CertificateWatch == nil || (name != certificateWarningStateKey && name != certificateErrorStateKey) {
				return errors.New("invalid alert edge state")
			}
		}
	}
	if o.config.CertificateWatch != nil {
		_, warningSeen := state.Previous[certificateWarningStateKey]
		_, errorSeen := state.Previous[certificateErrorStateKey]
		if warningSeen != errorSeen || (state.Previous[certificateWarningStateKey] && state.Previous[certificateErrorStateKey]) {
			return errors.New("invalid certificate alert state")
		}
	}
	for _, job := range state.Jobs {
		kinds := 0
		if job.Command != "" {
			kinds++
		}
		if len(job.Emails) != 0 {
			kinds++
		}
		if job.Webhook != nil {
			kinds++
			if job.Webhook.Index < 0 || job.Webhook.Index >= len(o.config.Webhooks) ||
				job.Webhook.Event.Alert != job.Name ||
				(job.Webhook.Event.State != "raised" && job.Webhook.Event.State != "cleared" && job.Webhook.Event.State != "active") {
				return errors.New("invalid queued alert notification")
			}
		}
		if job.Name == "" || kinds != 1 {
			return errors.New("invalid queued alert notification")
		}
		if state.Maintenance == nil && job.Maintenance != nil {
			return errors.New("maintenance notification requires maintenance state")
		}
	}
	if state.Maintenance != nil {
		name := o.config.Target.Alerts[0]
		alert := o.config.Alerts[name]
		values := maintenanceDetectorValues(alert, state.Loss, state.RTT)
		known := state.Last != 0 && maintenancePatternKnown(alert.Pattern, values)
		if state.Maintenance.Known != known ||
			(known && (state.Maintenance.Active != alert.Pattern.Match(values) ||
				state.Previous[name] != state.Maintenance.Active)) {
			return errors.New("invalid maintenance detector history")
		}
		if err := o.validateMaintenanceJobs(state); err != nil {
			return err
		}
	}
	if migrating {
		if err := o.saveState(state); err != nil {
			return err
		}
	}
	o.durable.state = state
	o.durable.lock, lock = lock, nil
	o.loss, o.rtt, o.previous = state.Loss, state.RTT, state.Previous
	return nil
}

// Close releases the exclusive maintenance owner lock after delivery stops.
func (o *AlertOutput) Close() error {
	if o.durable == nil || o.durable.lock == nil {
		return nil
	}
	return o.durable.lock.Close()
}

func makeAlertDirectory(dir string) error {
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if err := makeAlertDirectory(filepath.Dir(dir)); err != nil {
			return err
		}
		err := os.Mkdir(dir, 0700)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err == nil {
			fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			if err != nil {
				return err
			}
			err = unix.Fchmod(fd, 0700)
			_ = unix.Close(fd)
			if err != nil {
				return err
			}
		}
	} else if err != nil {
		return err
	}
	// Sync even if a previous attempt created the directory but failed its sync.
	parent, err := os.Open(filepath.Dir(dir))
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

// saveState publishes a complete snapshot before either notification delivery or
// receiver checkpointing. Any uncertain write poisons this instance until restart.
func (o *AlertOutput) saveState(state alertState) error {
	if len(state.Jobs) > alertQueueLimit {
		return errors.New("alert notification queue is full")
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(data) > alertStateLimit {
		return errAlertStateLimit
	}
	dir := filepath.Dir(o.config.StateFile)
	file, err := os.CreateTemp(dir, ".alert-*")
	if err != nil {
		return err
	}
	name := file.Name()
	defer os.Remove(name)
	if err := file.Chmod(0600); err != nil {
		_ = file.Close()
		return err
	}
	var stat unix.Stat_t
	err = unix.Fstat(int(file.Fd()), &stat)
	if err == nil && (stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0077 != 0 || stat.Uid != uint32(os.Geteuid())) {
		err = errors.New("new alert state must be an owner-private regular file")
	}
	if err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(name, o.config.StateFile)
	}
	if err == nil {
		var directory *os.File
		directory, err = os.Open(dir)
		if err == nil {
			err = directory.Sync()
			_ = directory.Close()
		}
	}
	return err
}

func (o *AlertOutput) emitDurable(msg message.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	d := o.durable
	if d.err != nil {
		return d.err
	}
	if o.config.LocalMaintenance && msg.Type == "fping" && len(msg.Data) == 0 {
		msg.Data = []map[string]any{{"host": o.config.Target.Host}}
	}
	if msg.Type != "fping" || len(msg.Data) != 1 || msg.Data[0] == nil ||
		math.IsNaN(msg.TS) || math.IsInf(msg.TS, 0) || msg.TS <= 0 ||
		(!o.config.LocalMaintenance && (msg.TS >= float64(math.MaxInt64) || math.Trunc(msg.TS) != msg.TS)) {
		return errors.New("durable alerts require one valid timestamped fping sample")
	}
	if !o.config.LocalMaintenance && int64(msg.TS) <= d.state.Last {
		o.wakeDelivery()
		return nil
	}
	// Evaluate on a detached copy: invalid input or queue exhaustion must not
	// advance the detector or timestamp in memory.
	next := &AlertOutput{ctx: o.ctx, config: o.config, maximum: o.maximum,
		loss: append([]AlertValue(nil), o.loss...), rtt: append([]AlertValue(nil), o.rtt...),
		previous: make(map[string]bool)}
	for name, value := range o.previous {
		next.previous[name] = value
	}
	if err := next.evaluate(msg); err != nil {
		return err
	}
	state := d.state
	if o.config.LocalMaintenance {
		if state.Last == math.MaxInt64 {
			return errors.New("local alert sequence exhausted")
		}
		state.Last++
		state.LocalTimestamp = msg.TS
	} else {
		state.Last = int64(msg.TS)
	}
	state.Loss, state.RTT, state.Previous = next.loss, next.rtt, next.previous
	if o.config.Maintenance != nil {
		m := *state.Maintenance
		state.Maintenance = &m
		alert := o.config.Alerts[o.config.Target.Alerts[0]]
		values := maintenanceDetectorValues(alert, state.Loss, state.RTT)
		m.Known = maintenancePatternKnown(alert.Pattern, values)
		m.Active = m.Known && alert.Pattern.Match(values)
		state.Maintenance = &m
		if !m.Known {
			state.Previous[o.config.Target.Alerts[0]] = o.previous[o.config.Target.Alerts[0]]
		}
		if err := o.reconcileMaintenance(&state, o.maintenanceNow()); err != nil {
			o.wakeDelivery()
			return err
		}
	} else {
		state.Jobs = append(append([]alertJob(nil), state.Jobs...), next.pending...)
	}
	if len(state.Jobs) > alertQueueLimit {
		o.wakeDelivery()
		return errors.New("alert notification queue is full")
	}
	if err := o.saveState(state); err != nil {
		if errors.Is(err, errAlertStateLimit) {
			o.wakeDelivery()
			return err
		}
		d.err = fmt.Errorf("persist alert state (restart required): %w", err)
		return d.err
	}
	d.state = state
	o.loss, o.rtt, o.previous = state.Loss, state.RTT, state.Previous
	if o.config.Maintenance == nil {
		for _, text := range next.logs {
			logging.Printf("ashtray.smokeping.alerts", "INFO", "%s", text)
		}
	}
	o.wakeDelivery()
	return nil
}

func (o *AlertOutput) wakeDelivery() {
	select {
	case o.durable.wake <- struct{}{}:
	default:
	}
}

// RunDelivery retries durable notifications on startup, new samples and every
// thirty seconds. Run once per output. Network/command work never holds Emit's
// mutex. Each pass attempts at most sixteen jobs, stopping on its first error.
func (o *AlertOutput) RunDelivery(ctx context.Context) {
	if o.durable == nil {
		return
	}
	o.durable.worker.Lock()
	defer o.durable.worker.Unlock()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		var nextBoundary time.Time
		var hasBoundary bool
		if o.config.Maintenance != nil {
			now := o.maintenanceNow()
			nextBoundary, hasBoundary = o.config.Maintenance.NextBoundaryAfter(o.config.Target.Path, o.config.Sender, now)
			if err := o.reconcileMaintenanceAt(); err != nil {
				logging.Printf("ashtray.smokeping.alerts", "WARNING", "maintenance reconciliation: %v", err)
			}
		}
		o.retryDelivery(ctx)
		var timer *time.Timer
		var boundary <-chan time.Time
		if hasBoundary {
			timer = time.NewTimer(nextBoundary.Sub(o.maintenanceNow()))
			boundary = timer.C
		}
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-ticker.C:
		case <-o.durable.wake:
		case <-boundary:
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

func (o *AlertOutput) retryDelivery(ctx context.Context) {
	for i := 0; i < 16 && ctx.Err() == nil; i++ {
		o.mu.Lock()
		d := o.durable
		if d.err != nil || len(d.state.Jobs) == 0 ||
			(o.config.Maintenance != nil && o.maintenanceSuppressed(o.maintenanceNow())) {
			o.mu.Unlock()
			return
		}
		job := d.state.Jobs[0]
		o.mu.Unlock()
		if err := o.deliver(job); err != nil {
			if !errors.Is(err, errMaintenanceDeliveryDeferred) {
				logging.Printf("ashtray.smokeping.alerts", "WARNING", "sender %q target %q queued delivery failed: %v", o.config.Sender, o.config.Target.Path, err)
			}
			return
		}
		o.mu.Lock()
		if d.err != nil {
			o.mu.Unlock()
			return
		}
		state := d.state
		state.Jobs = append([]alertJob(nil), state.Jobs[1:]...)
		err := o.saveState(state)
		if err != nil {
			d.err = fmt.Errorf("persist alert delivery (restart required): %w", err)
		} else {
			d.state = state
		}
		o.mu.Unlock()
		if err != nil {
			logging.Printf("ashtray.smokeping.alerts", "WARNING", "%v", d.err)
			return
		}
	}
	if ctx.Err() == nil {
		o.wakeDelivery()
	}
}
