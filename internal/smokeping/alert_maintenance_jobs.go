package smokeping

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"time"
)

func maintenancePayloadHash(job alertJob) (string, error) {
	if job.Maintenance != nil {
		meta := *job.Maintenance
		meta.PayloadHash = ""
		job.Maintenance = &meta
	}
	data, err := json.Marshal(job)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

// validateMaintenanceJobs accepts old webhook-only jobs without metadata,
// deriving their fanout position from their persisted webhook event.
func (o *AlertOutput) validateMaintenanceJobs(state alertState) error {
	if len(state.Jobs) == 0 {
		return nil
	}
	name := o.config.Target.Alerts[0]
	expected := o.buildAlertJobs(name, o.config.Alerts[name], false, 1, 0, nil, nil, time.Time{})
	var previous *maintenanceJob
	var previousJob alertJob
	var previousLegacy bool
	for _, job := range state.Jobs {
		if job.Name != name {
			return errors.New("invalid maintenance alert job")
		}
		meta := job.Maintenance
		legacy := meta == nil
		if legacy {
			if job.Webhook == nil || len(expected) != len(o.config.Webhooks) {
				return errors.New("invalid legacy maintenance alert job")
			}
			meta = &maintenanceJob{Index: job.Webhook.Index, Count: len(expected), State: job.Webhook.Event.State}
		}
		if meta.Count != len(expected) || meta.Index < 0 || meta.Index >= meta.Count ||
			(meta.State != "raised" && meta.State != "cleared") {
			return errors.New("invalid maintenance alert metadata")
		}
		if !legacy && (meta.Sequence <= 0 || meta.Sequence > state.Last || meta.Timestamp <= 0 ||
			math.IsNaN(meta.Timestamp) || math.IsInf(meta.Timestamp, 0) ||
			(!o.config.LocalMaintenance && meta.Timestamp != float64(meta.Sequence))) {
			return errors.New("invalid maintenance alert transition identity")
		}
		if !legacy {
			hash, err := maintenancePayloadHash(job)
			if err != nil || hash != meta.PayloadHash {
				return errors.New("invalid maintenance alert payload")
			}
		}
		destination := expected[meta.Index]
		if destination.Command != "" {
			if job.Command != destination.Command || job.Webhook != nil || len(job.Emails) != 0 {
				return errors.New("invalid maintenance command destination")
			}
		} else if len(destination.Emails) != 0 {
			if job.Command != "" || job.Webhook != nil || !reflect.DeepEqual(job.Emails, destination.Emails) {
				return errors.New("invalid maintenance email destinations")
			}
		} else if job.Webhook == nil || job.Webhook.Index != destination.Webhook.Index {
			return errors.New("invalid maintenance webhook destination")
		}
		if job.Webhook != nil {
			event := job.Webhook.Event
			if event.Alert != name || event.Target != o.config.Target.Path || event.Host != o.config.Target.Host ||
				event.Sender != o.config.Sender || event.State != meta.State ||
				(o.config.LocalMaintenance && (event.Sequence <= 0 || event.Sequence > state.Last ||
					event.Timestamp <= 0 || math.IsNaN(event.Timestamp) || math.IsInf(event.Timestamp, 0))) ||
				(!o.config.LocalMaintenance && event.Sequence != 0) ||
				(!legacy && (event.Timestamp != meta.Timestamp ||
					(o.config.LocalMaintenance && event.Sequence != meta.Sequence))) {
				return errors.New("invalid maintenance webhook event")
			}
		}
		if previous != nil {
			if previous.Index+1 < previous.Count {
				if meta.Index != previous.Index+1 || meta.State != previous.State ||
					legacy != previousLegacy || (!legacy && (meta.Sequence != previous.Sequence || meta.Timestamp != previous.Timestamp)) ||
					(previousJob.Webhook != nil && job.Webhook != nil && !reflect.DeepEqual(previousJob.Webhook.Event, job.Webhook.Event)) {
					return errors.New("invalid maintenance alert fanout")
				}
			} else if meta.Index != 0 || meta.State == previous.State ||
				(!legacy && !previousLegacy && meta.Sequence <= previous.Sequence) {
				return errors.New("invalid maintenance alert transition order")
			}
		}
		previous, previousJob, previousLegacy = meta, job, legacy
	}
	if previous.Index != previous.Count-1 || (previous.State == "raised") != state.Maintenance.Queued {
		return errors.New("invalid maintenance queued state")
	}
	return nil
}
