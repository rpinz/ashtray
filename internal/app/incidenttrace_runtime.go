package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/rpinz/ashtray/internal/incidenttrace"
	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/smokeping"
	"github.com/rpinz/ashtray/internal/web"
)

type incidentDiagnostics struct {
	settings    IncidentTraceSettings
	manager     *incidenttrace.Manager
	events      chan smokeping.IncidentTransition
	generations map[string]*atomic.Uint64
	outputs     map[string]string
	queueDrops  atomic.Uint64
	logDrop     func(string)
}

// ValidateIncidentDiagnostics applies the runtime's local incident checks
// without executing probes, resolving names, or starting diagnostic work.
func ValidateIncidentDiagnostics(cfg Config) error {
	auth, err := web.LoadDashboardAuth(cfg.DashboardAuthFile)
	if err != nil {
		return err
	}
	d, err := newIncidentDiagnostics(cfg, auth)
	if d != nil {
		d.manager.Close()
	}
	return err
}

// Incident tracing is configured exclusively by the local process environment.
func newIncidentDiagnostics(cfg Config, auth *web.DashboardAuth) (*incidentDiagnostics, error) {
	path, pathSet := os.LookupEnv("ASHTRAY_INCIDENT_TRACE_CONFIG")
	vantage, vantageSet := os.LookupEnv("ASHTRAY_INCIDENT_TRACE_VANTAGE")
	if !pathSet && !vantageSet {
		return nil, nil
	}
	if !pathSet || !vantageSet || path == "" || vantage == "" {
		return nil, errors.New("incident tracing requires both local config and vantage")
	}
	if cfg.SmokeSlave != nil {
		return nil, errors.New("incident tracing is not supported on remotely configured senders")
	}
	if auth == nil || cfg.DashboardOutput == "" {
		return nil, errors.New("incident tracing requires an authenticated dashboard")
	}
	settings, err := LoadIncidentTraceConfig(path, cfg, vantage)
	if err != nil {
		return nil, err
	}
	d := &incidentDiagnostics{settings: settings, events: make(chan smokeping.IncidentTransition, 128),
		logDrop: func(reason string) {
			logging.Printf("ashtray.incidenttrace", "WARNING", "incident capture dropped: %s", reason)
		},
		generations: make(map[string]*atomic.Uint64), outputs: make(map[string]string)}
	for target, host := range settings.Trace.Targets {
		source := smokeSourceID(target)
		found := ""
		for _, name := range cfg.ProbeOutputs[source] {
			alert, ok := cfg.SmokeAlerts[name]
			if !ok {
				continue
			}
			if found != "" || alert.Target.Path != target || alert.Target.Host != host ||
				alert.Sender != "" || alert.StateFile != "" || len(alert.Target.Alerts) == 0 {
				return nil, fmt.Errorf("incident target %q has ineligible local detectors", target)
			}
			found = name
		}
		if found == "" {
			return nil, fmt.Errorf("incident target %q has no routed local detector", target)
		}
		if _, err := smokeping.NewAlertOutput(context.Background(), cfg.SmokeAlerts[found]); err != nil {
			return nil, fmt.Errorf("incident target %q has invalid local detectors: %w", target, err)
		}
		for otherSource, routes := range cfg.ProbeOutputs {
			if otherSource == source {
				continue
			}
			for _, name := range routes {
				if name == found {
					return nil, fmt.Errorf("incident target %q shares its alert output", target)
				}
			}
		}
		if _, exists := d.outputs[found]; exists {
			return nil, errors.New("incident targets share an alert output")
		}
		d.outputs[found] = target
		d.generations[target] = new(atomic.Uint64)
	}
	d.manager, err = incidenttrace.New(settings.Trace)
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (d *incidentDiagnostics) configureAlert(name string, cfg *smokeping.AlertOutputConfig) {
	if d == nil {
		return
	}
	if target, ok := d.outputs[name]; ok {
		cfg.IncidentTransitions = &smokeping.IncidentTransitionSink{Events: d.events, Generation: d.generations[target], Dropped: &d.queueDrops}
	}
}

func (d *incidentDiagnostics) run(ctx context.Context) {
	lastLog := make(map[string]time.Time)
	report := func(reason string) {
		now := time.Now()
		if previous := lastLog[reason]; previous.IsZero() || now.Sub(previous) >= time.Minute {
			d.logDrop(reason)
			lastLog[reason] = now
		}
	}
	flushQueue := func() {
		if d.queueDrops.Swap(0) != 0 {
			report("queue full")
		}
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	defer flushQueue()
	for {
		select {
		case <-ctx.Done():
			if len(d.events) != 0 {
				report("cancelled")
			}
			return
		case <-ticker.C:
			flushQueue()
		case event := <-d.events:
			generation := d.generations[event.Target]
			if ctx.Err() != nil {
				report("cancelled")
				continue
			}
			if generation == nil || generation.Load() != event.Generation {
				report("superseded")
				continue
			}
			var err error
			if event.Active {
				_, err = d.manager.Capture(ctx, event.Target, incidenttrace.Incident)
			} else {
				_, err = d.manager.CaptureHealthyIfCurrent(ctx, event.Target, generation, event.Generation)
			}
			if err != nil {
				switch {
				case errors.Is(err, incidenttrace.ErrBusy):
					report("busy")
				case errors.Is(err, incidenttrace.ErrCooldown):
					report("cooldown")
				case errors.Is(err, incidenttrace.ErrSuperseded):
					report("superseded")
				case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, incidenttrace.ErrClosed):
					report("cancelled")
				default:
					report("admission error")
				}
			}
		}
	}
}
