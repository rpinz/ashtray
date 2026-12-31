package smokeping

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type receiverMaintenanceRuntime struct {
	barrier *ReceiverMaintenanceBarrier
	control http.Handler
	master  *Master
}

func maintenanceSampleMAC(secret []byte, sender, generation, data string) []byte {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte("ashtray-maintenance-sample-v1\x00" + sender + "\x00" + generation + "\x00" + data))
	return mac.Sum(nil)
}

func maintenanceSampleReplyMAC(secret []byte, sender, generation, data string) []byte {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte("ashtray-maintenance-sample-ack-v1\x00" + sender + "\x00" + generation + "\x00" + data))
	return mac.Sum(nil)
}

// EnableMaintenance installs the narrow single-target receiver barrier before
// serving requests. All observations and both durable gap markers share the
// same journal and barrier lock. Call CloseMaintenance after HTTP shutdown.
// Callers must also reject alert detectors, watches and incident tracing.
func (m *Master) EnableMaintenance(path string, cfg ReceiverMaintenanceBarrierConfig) error {
	if m.senders != nil {
		if len(m.senders) != 1 {
			return errors.New("coordinated maintenance requires exactly one sender")
		}
		m = m.senders[cfg.Sender]
		if m == nil {
			return errors.New("coordinated maintenance sender does not match")
		}
	}
	if m.maintenance != nil || len(m.secret) < 32 || cfg.Generation != 1 ||
		cfg.Sender != m.name || len(m.targets) != 1 || m.targets[cfg.Target] == nil ||
		m.journalFile == "" || !filepath.IsAbs(m.journalFile) || len(m.rawLogs) != 0 ||
		m.durableUpdate != nil || m.onUpdate != nil || cfg.Binding != "" {
		return errors.New("unsupported coordinated maintenance receiver")
	}
	identity, err := m.journalTargetIdentity(cfg.Target)
	if err != nil {
		return err
	}
	digest := sha256.New()
	_, _ = fmt.Fprintf(digest, "%s\x00%s\x00%s\x00", m.name, m.journalFile, identity)
	_, _ = digest.Write(m.secret)
	cfg.Binding = hex.EncodeToString(digest.Sum(nil))
	barrier, err := OpenReceiverMaintenanceBarrier(path, cfg)
	if err != nil {
		return err
	}
	runtime := &receiverMaintenanceRuntime{barrier: barrier, master: m}
	runtime.control, err = newReceiverMaintenanceControlHandler(barrier, m.secret,
		func(cfg ReceiverMaintenanceBarrierConfig) error { return runtime.writeGapMarker(cfg.Start) },
		func(cfg ReceiverMaintenanceBarrierConfig) error { return runtime.writeGapMarker(cfg.End) })
	if err != nil {
		_ = barrier.Close()
		return err
	}
	m.maintenance = runtime
	return nil
}

// CloseMaintenance releases the receiver checkpoint after requests have drained.
func (m *Master) CloseMaintenance() error {
	if m.senders != nil {
		var result error
		for _, sender := range m.senders {
			result = errors.Join(result, sender.CloseMaintenance())
		}
		return result
	}
	if m.maintenance != nil {
		return m.maintenance.barrier.Close()
	}
	return nil
}

func (r *receiverMaintenanceRuntime) writeGapMarker(at time.Time) error {
	m := r.master
	path := r.barrier.config.Target
	values := make([]string, m.pings[path]+3)
	for i := range values {
		values[i] = "U"
	}
	update := slaveRecord{Path: path, Time: at.Unix(), Values: values}
	data := "/" + path + "\t" + strconv.FormatInt(update.Time, 10) + "\t" + strings.Join(values, ":")
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.applyJournaled(data, []slaveRecord{update})
}

func (r *receiverMaintenanceRuntime) apply(now time.Time, generation uint64, updates []slaveRecord, apply func() error) error {
	cfg := r.barrier.config
	if generation == cfg.Generation {
		for _, update := range updates {
			if update.Path != cfg.Target || update.Time <= cfg.End.Unix() || update.Time > now.Unix() {
				return errors.New("coordinated sample is outside the post-maintenance interval")
			}
		}
		if err := r.barrier.Resume(now, func(cfg ReceiverMaintenanceBarrierConfig) error {
			return r.writeGapMarker(cfg.End)
		}); err != nil {
			return err
		}
	}
	return r.barrier.ApplySample(now, generation, apply)
}
