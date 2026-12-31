package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"reflect"
	"time"

	"github.com/rpinz/ashtray/internal/app"
	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/web"
)

func ashtrayReloadScope(cfg app.Config) error {
	for _, name := range []string{"ASHTRAY_MAINTENANCE_FILE", "ASHTRAY_INCIDENT_TRACE_CONFIG", "ASHTRAY_INCIDENT_TRACE_VANTAGE", "ASHTRAY_TIMING_DIAGNOSTICS_CONFIG", "ASHTRAY_PUBLIC_STATUS_CONFIG"} {
		if _, set := os.LookupEnv(name); set {
			return fmt.Errorf("%s is enabled", name)
		}
	}
	if cfg.DashboardOutput == "" || cfg.Layout != nil || len(cfg.Probes) == 0 ||
		len(cfg.Prometheus) != 0 || cfg.MetricsListen != "" || len(cfg.Graphite) != 0 || len(cfg.ZeroMQ) != 0 ||
		len(cfg.RRD) != 0 || len(cfg.SmokeRRD) != 0 || len(cfg.Whisper) != 0 ||
		len(cfg.CustomOutputs) != 0 || len(cfg.CustomProbes) != 0 ||
		len(cfg.MTRProbes) != 0 || len(cfg.CommandProbes) != 0 || len(cfg.LogProbes) != 0 ||
		len(cfg.SmokeTargets) != 0 || cfg.SmokeMaster != nil || cfg.SmokeSlave != nil ||
		len(cfg.SmokeDNSProbes) != 0 || len(cfg.SmokeSendEmailProbes) != 0 ||
		len(cfg.SmokeQstatProbes) != 0 || len(cfg.SmokeSipSakProbes) != 0 ||
		len(cfg.SmokeIRTTProbes) != 0 || len(cfg.SmokeNFSProbes) != 0 ||
		len(cfg.SmokeAnotherDNSProbes) != 0 || len(cfg.SmokeAnotherSSHProbes) != 0 ||
		len(cfg.SmokeSSHProbes) != 0 || len(cfg.SmokeEchoPingProbes) != 0 ||
		len(cfg.SmokeCurlProbes) != 0 || len(cfg.SmokeWebProxyFilterProbes) != 0 ||
		len(cfg.SmokeTCPProbes) != 0 || len(cfg.SmokeTraceroutePingProbes) != 0 ||
		len(cfg.SmokeAlerts) != 0 || len(cfg.SmokeRemoteAlerts) != 0 ||
		len(cfg.SmokeRawLogs) != 0 || len(cfg.SmokeRemoteRawLogs) != 0 ||
		len(cfg.SmokeCertificateWatches) != 0 || cfg.SmokeSenderSilenceAlert != nil ||
		cfg.SmokeSerialSchedule != nil || len(cfg.SmokeSchedules) != 0 ||
		cfg.MetricsAuthFile != "" || cfg.MetricsTLS != nil || len(cfg.ProbeOutputs) != len(cfg.Probes) {
		return errors.New("replacement requires dashboard-only built-in fping probes with default layout and no other outputs or probe types")
	}
	for _, probe := range cfg.Probes {
		outputs := cfg.ProbeOutputs[probe.Name]
		if probe.SmokeMode || probe.DynamicAddressFile != "" || len(outputs) != 1 || outputs[0] != cfg.DashboardOutput {
			return fmt.Errorf("probe %q must route only to the dashboard", probe.Name)
		}
	}
	return nil
}

func validateAshtrayReplacement(ctx context.Context, current, next app.Config) error {
	if err := ashtrayReloadScope(current); err != nil {
		return err
	}
	if err := ashtrayReloadScope(next); err != nil {
		return err
	}
	if current.Bind != next.Bind || current.RuntimeDir != next.RuntimeDir ||
		current.PIDFile != next.PIDFile || current.DashboardOutput != next.DashboardOutput ||
		current.DashboardAuthFile != next.DashboardAuthFile ||
		!reflect.DeepEqual(current.Logging, next.Logging) ||
		!app.ReloadLoggingUnchanged(current, next) ||
		!reflect.DeepEqual(current.PluginPaths, next.PluginPaths) {
		return errors.New("changing listener, runtime directory, PID file, dashboard security, logging or plugin paths requires restart")
	}
	if _, err := web.LoadDashboardAuth(next.DashboardAuthFile); err != nil {
		return err
	}
	return app.PreflightProbes(ctx, next)
}

type ashtrayHandover struct {
	candidate app.Config
	reply     chan error
}

func runAshtrayReload(ctx context.Context, initial app.Config, home, bindOverride string, tlsConfig *tls.Config, signals <-chan os.Signal, ready func(), diagnostics io.Writer) error {
	raw, err := net.Listen("tcp", initial.Bind)
	if err != nil {
		return fmt.Errorf("listen %s: %w", initial.Bind, err)
	}
	owner, ok := raw.(*net.TCPListener)
	if !ok {
		raw.Close()
		return errors.New("dashboard reload requires a TCP listener")
	}
	defer owner.Close()
	fmt.Fprintln(diagnostics, "Go preview dashboard listening on", owner.Addr())
	applied := make(chan app.Config)
	requests := make(chan ashtrayHandover)
	load := func() (app.Config, error) {
		cfg, err := app.LoadConfig(home)
		if err == nil {
			if bindOverride != "" {
				cfg.Bind = bindOverride
			}
			cfg.DashboardAuthFile = initial.DashboardAuthFile
			for _, warning := range cfg.Warnings {
				logging.Printf("ashtray", "WARNING", "configuration reload: %s", warning)
			}
		}
		return cfg, err
	}
	run := func(runCtx context.Context, listener net.Listener, cfg app.Config, runReady func()) error {
		handover := func(ctx context.Context, candidate app.Config) error {
			request := ashtrayHandover{candidate: candidate, reply: make(chan error, 1)}
			select {
			case requests <- request:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case err := <-request.reply:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		report := func(ctx context.Context, candidate app.Config) {
			select {
			case applied <- candidate:
			case <-ctx.Done():
			}
		}
		return app.RunReadyManagedReload(runCtx, listener, cfg, runReady, signals, load, handover, report)
	}
	start := func(cfg app.Config) (*smokeGeneration, error) {
		g, err := startDashboardGeneration(ctx, cfg, owner, tlsConfig, run)
		if err != nil {
			return nil, err
		}
		if err := waitSmokeReady(ctx, g); err != nil {
			g.cancel()
			return nil, err
		}
		return g, nil
	}
	current := initial
	generation, err := start(current)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	if ready != nil {
		ready()
	}
	var fallback *app.Config
	recoverPrevious := func(cfg app.Config) (*smokeGeneration, error) {
		for ctx.Err() == nil {
			g, err := start(cfg)
			if err == nil {
				logging.Printf("ashtray", "WARNING", "previous Ashtray configuration restored")
				return g, nil
			}
			if errors.Is(err, app.ErrShutdownIncomplete) {
				return nil, fmt.Errorf("automatic rollback stopped because resource ownership is uncertain: %w", err)
			}
			if ctx.Err() != nil {
				break
			}
			logging.Printf("ashtray", "ERROR", "Ashtray rollback failed; retrying: %v", err)
			timer := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
		return nil, ctx.Err()
	}
	for {
		select {
		case <-ctx.Done():
			generation.cancel()
			if err := <-generation.done; errors.Is(err, app.ErrShutdownIncomplete) {
				return err
			}
			return nil
		case updated := <-applied:
			current = updated
		case err := <-generation.done:
			if errors.Is(err, app.ErrShutdownIncomplete) {
				return fmt.Errorf("automatic rollback stopped because resource ownership is uncertain: %w", err)
			}
			if ctx.Err() != nil {
				return nil
			}
			if fallback == nil {
				if err == nil {
					return errors.New("Ashtray runtime stopped unexpectedly")
				}
				return err
			}
			logging.Printf("ashtray", "ERROR", "reloaded Ashtray runtime failed; rolling back: %v", err)
			current = *fallback
			fallback = nil
			generation, err = recoverPrevious(current)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		case request := <-requests:
			checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err := validateAshtrayReplacement(checkCtx, current, request.candidate)
			cancel()
			request.reply <- err
			if err != nil {
				continue
			}
			stopErr := <-generation.done
			if errors.Is(stopErr, app.ErrShutdownIncomplete) {
				return fmt.Errorf("reload stopped because resource ownership is uncertain: %w", stopErr)
			}
			if ctx.Err() != nil {
				return nil
			}
			var next *smokeGeneration
			if stopErr == nil {
				checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				err = validateAshtrayReplacement(checkCtx, current, request.candidate)
				cancel()
				if err == nil {
					next, err = start(request.candidate)
				}
			} else {
				err = fmt.Errorf("previous runtime shutdown: %w", stopErr)
			}
			if ctx.Err() != nil {
				if next != nil {
					next.cancel()
					<-next.done
				}
				return nil
			}
			if err != nil {
				if errors.Is(err, app.ErrShutdownIncomplete) {
					return fmt.Errorf("automatic rollback stopped because resource ownership is uncertain: %w", err)
				}
				logging.Printf("ashtray", "ERROR", "Ashtray replacement failed; rolling back: %v", err)
				generation, err = recoverPrevious(current)
				if err != nil {
					if ctx.Err() != nil {
						return nil
					}
					return err
				}
				fallback = nil
				continue
			}
			previous := current
			current, generation, fallback = request.candidate, next, &previous
			logging.Printf("ashtray", "INFO", "Ashtray configuration replaced")
		}
	}
}
