package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/rpinz/ashtray/internal/app"
	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/rrd"
	"github.com/rpinz/ashtray/internal/timeseries"
	"github.com/rpinz/ashtray/internal/web"
)

// smokeReloadScope excludes components with queues, independent listeners,
// mutable external state or non-durable in-memory notification state.
func smokeReloadScope(cfg app.Config) error {
	for _, name := range []string{"ASHTRAY_MAINTENANCE_FILE", "ASHTRAY_INCIDENT_TRACE_CONFIG", "ASHTRAY_INCIDENT_TRACE_VANTAGE", "ASHTRAY_TIMING_DIAGNOSTICS_CONFIG", "ASHTRAY_PUBLIC_STATUS_CONFIG"} {
		if _, set := os.LookupEnv(name); set {
			return fmt.Errorf("%s is enabled", name)
		}
	}
	if cfg.DashboardOutput == "" || cfg.SmokeMaster != nil || cfg.SmokeSlave != nil ||
		cfg.SmokeHasSlaveAssignments || len(cfg.SmokeNativeSlaves) != 0 ||
		len(cfg.SmokeDynamicTargets) != 0 || len(cfg.SmokeAlerts) != 0 ||
		len(cfg.SmokeSendEmailProbes) != 0 ||
		len(cfg.SmokeRemoteAlerts) != 0 || len(cfg.SmokeRawLogs) != 0 ||
		len(cfg.SmokeRemoteRawLogs) != 0 || len(cfg.SmokeCertificateWatches) != 0 ||
		cfg.SmokeSenderSilenceAlert != nil || len(cfg.Prometheus) != 0 || cfg.MetricsListen != "" ||
		len(cfg.CustomOutputs) != 0 || len(cfg.CustomProbes) != 0 ||
		len(cfg.Graphite) != 0 || len(cfg.ZeroMQ) != 0 || len(cfg.RRD) != 0 || len(cfg.Whisper) != 0 {
		return errors.New("reload requires standalone native SmokePing without distributed, alert, SendEmail, rawlog, dynamic, custom or extra output features")
	}
	return nil
}

func validateSmokeReplacement(ctx context.Context, current, next app.Config) error {
	if err := smokeReloadScope(next); err != nil {
		return err
	}
	if current.Bind != next.Bind || current.RuntimeDir != next.RuntimeDir || current.PIDFile != next.PIDFile ||
		current.DashboardOutput != next.DashboardOutput || current.DashboardAuthFile != next.DashboardAuthFile {
		return errors.New("changing listener, runtime directory, PID file or dashboard security requires restart")
	}
	byFilename := make(map[string]rrd.SmokeConfig, len(current.SmokeRRD))
	for _, store := range current.SmokeRRD {
		byFilename[store.Filename] = store
	}
	for _, store := range next.SmokeRRD {
		if previous, ok := byFilename[store.Filename]; ok && !reflect.DeepEqual(previous, store) {
			return fmt.Errorf("changing existing RRD configuration %q requires restart and migration", store.Filename)
		}
	}
	for source, target := range next.SmokeTargets {
		if old, ok := current.SmokeTargets[source]; ok {
			if old.Path != target.Path || old.Host != target.Host {
				return fmt.Errorf("changing existing target identity %q requires restart and migration", target.Path)
			}
			if !reflect.DeepEqual(current.SmokeRRD["rrd_"+source], next.SmokeRRD["rrd_"+source]) {
				return fmt.Errorf("changing existing RRD configuration %q requires restart and migration", target.Path)
			}
		}
	}
	if _, err := web.LoadDashboardAuth(next.DashboardAuthFile); err != nil {
		return err
	}
	if err := app.PreflightProbes(ctx, next); err != nil {
		return err
	}
	type existingFile struct {
		source string
		info   os.FileInfo
	}
	var previousFiles, nextFiles []existingFile
	for source, target := range current.SmokeTargets {
		if err := ctx.Err(); err != nil {
			return err
		}
		store, ok := current.SmokeRRD["rrd_"+source]
		if !ok {
			return fmt.Errorf("target %q has no RRD", target.Path)
		}
		filename, err := smokeReloadRRDFilename(store, source, target.Host)
		if err != nil {
			return err
		}
		info, err := os.Stat(filename)
		if err == nil {
			previousFiles = append(previousFiles, existingFile{source, info})
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for source, target := range next.SmokeTargets {
		if err := ctx.Err(); err != nil {
			return err
		}
		store, ok := next.SmokeRRD["rrd_"+source]
		if !ok {
			return fmt.Errorf("target %q has no RRD", target.Path)
		}
		output, err := rrd.NewSmoke(ctx, store)
		if err != nil {
			return fmt.Errorf("target %q: %w", target.Path, err)
		}
		filename, err := smokeReloadRRDFilename(store, source, target.Host)
		if err != nil {
			return err
		}
		info, statErr := os.Stat(filename)
		if statErr == nil {
			for _, old := range previousFiles {
				if old.source != source && os.SameFile(info, old.info) {
					return fmt.Errorf("target %q aliases existing target %q RRD", target.Path, old.source)
				}
			}
			for _, other := range nextFiles {
				if os.SameFile(info, other.info) {
					return fmt.Errorf("target %q aliases target %q RRD", target.Path, other.source)
				}
			}
			nextFiles = append(nextFiles, existingFile{source, info})
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
		last, exists, err := output.LastUpdate(ctx, filename)
		if err != nil {
			return fmt.Errorf("target %q: %w", target.Path, err)
		}
		if exists && last > time.Now().Unix() {
			return fmt.Errorf("target %q has a future RRD timestamp", target.Path)
		}
	}
	return nil
}

func smokeReloadRRDFilename(store rrd.SmokeConfig, source, host string) (string, error) {
	filename, err := timeseries.Filename(store.Filename, "", message.Message{Type: "fping", Source: source}, map[string]any{"host": host})
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(filename) {
		filename = filepath.Join(store.BaseDir, filename)
	}
	return filename, nil
}

type smokeGeneration struct {
	cancel context.CancelFunc
	ready  chan struct{}
	done   chan error
}

func startSmokeGeneration(ctx context.Context, cfg app.Config, owner *net.TCPListener, tlsConfig *tls.Config) (*smokeGeneration, error) {
	return startDashboardGeneration(ctx, cfg, owner, tlsConfig, func(ctx context.Context, listener net.Listener, cfg app.Config, ready func()) error {
		return app.RunReady(ctx, listener, cfg, ready)
	})
}

func startDashboardGeneration(ctx context.Context, cfg app.Config, owner *net.TCPListener, tlsConfig *tls.Config, run func(context.Context, net.Listener, app.Config, func()) error) (*smokeGeneration, error) {
	file, err := owner.File()
	if err != nil {
		return nil, fmt.Errorf("duplicate dashboard listener: %w", err)
	}
	listener, err := net.FileListener(file)
	_ = file.Close()
	if err != nil {
		return nil, fmt.Errorf("duplicate dashboard listener: %w", err)
	}
	if tlsConfig != nil {
		listener = tls.NewListener(listener, tlsConfig)
	}
	runCtx, cancel := context.WithCancel(ctx)
	g := &smokeGeneration{cancel: cancel, ready: make(chan struct{}), done: make(chan error, 1)}
	go func() {
		defer listener.Close()
		g.done <- run(runCtx, listener, cfg, func() { close(g.ready) })
	}()
	return g, nil
}

func waitSmokeReady(ctx context.Context, g *smokeGeneration) error {
	select {
	case err := <-g.done:
		if err == nil {
			return errors.New("runtime stopped before readiness")
		}
		return err
	case <-ctx.Done():
		g.cancel()
		<-g.done
		return ctx.Err()
	case <-g.ready:
		select {
		case err := <-g.done:
			if err == nil {
				return errors.New("runtime stopped during startup")
			}
			return err
		default:
			return nil
		}
	}
}

// runSmokeReload owns the listening socket and serializes runtime generations.
func runSmokeReload(ctx context.Context, initial app.Config, home, path string, filters []string, tlsConfig *tls.Config, signals <-chan os.Signal, ready func(), diagnostics io.Writer) error {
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

	start := func(cfg app.Config) (*smokeGeneration, error) {
		g, err := startSmokeGeneration(ctx, cfg, owner, tlsConfig)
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
				logging.Printf("ashtray", "WARNING", "previous SmokePing configuration restored")
				return g, nil
			}
			if errors.Is(err, app.ErrShutdownIncomplete) {
				return nil, fmt.Errorf("automatic rollback stopped because resource ownership is uncertain: %w", err)
			}
			if ctx.Err() != nil {
				break
			}
			logging.Printf("ashtray", "ERROR", "SmokePing rollback failed; retrying: %v", err)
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
		case err := <-generation.done:
			if errors.Is(err, app.ErrShutdownIncomplete) {
				return fmt.Errorf("automatic rollback stopped because resource ownership is uncertain: %w", err)
			}
			if ctx.Err() != nil {
				return nil
			}
			if fallback == nil {
				if err == nil {
					return errors.New("SmokePing runtime stopped unexpectedly")
				}
				return err
			}
			logging.Printf("ashtray", "ERROR", "reloaded SmokePing runtime failed; rolling back: %v", err)
			current = *fallback
			fallback = nil
			generation, err = recoverPrevious(current)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		case _, ok := <-signals:
			if !ok {
				signals = nil
				continue
			}
			if ctx.Err() != nil {
				continue
			}
			candidate, err := app.LoadSmokePingConfigFiltered(home, path, filters)
			if err == nil {
				for _, warning := range candidate.Warnings {
					logging.Printf("ashtray", "WARNING", "SmokePing reload: %s", warning)
				}
				candidate.Bind, candidate.DashboardAuthFile = current.Bind, current.DashboardAuthFile
				if reflect.DeepEqual(current, candidate) {
					logging.Printf("ashtray", "INFO", "SmokePing configuration unchanged")
					continue
				}
				checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				err = validateSmokeReplacement(checkCtx, current, candidate)
				cancel()
			}
			if err != nil {
				logging.Printf("ashtray", "WARNING", "SmokePing configuration reload rejected: %v", err)
				continue
			}
			if ctx.Err() != nil {
				continue
			}
			generation.cancel()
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
				err = validateSmokeReplacement(checkCtx, current, candidate)
				cancel()
				if err == nil {
					next, err = start(candidate)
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
				logging.Printf("ashtray", "ERROR", "SmokePing replacement failed; rolling back: %v", err)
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
			current, generation, fallback = candidate, next, &previous
			logging.Printf("ashtray", "INFO", "SmokePing configuration reloaded")
		}
	}
}
