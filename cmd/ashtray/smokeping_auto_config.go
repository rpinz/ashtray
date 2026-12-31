package main

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"time"

	"github.com/rpinz/ashtray/internal/app"
	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func configureSmokeSender(cfg *app.Config, masterURL, sender, secret string) {
	cfg.SmokeSlave = &smokeping.SlaveConfig{MasterURL: masterURL, SlaveName: sender, SecretFile: secret, CacheDir: cfg.RuntimeDir, Targets: cfg.SmokeTargets}
	cfg.DashboardOutput = ""
	cfg.SmokeRRD = nil
	cfg.SmokeAlerts = nil
	cfg.SmokeRawLogs = nil
	for source := range cfg.SmokeTargets {
		cfg.ProbeOutputs[source] = []string{"smoke_slave"}
	}
}

type senderUpdate struct {
	config      app.Config
	assignments []smokeping.SenderAssignment
}

func runAutoConfigSender(ctx context.Context, cfg app.Config, assignments []smokeping.SenderAssignment, localPath, sender string, interval time.Duration,
	fetch func(context.Context) ([]smokeping.SenderAssignment, error), ready func()) error {
	return runAutomaticSender(ctx, cfg, assignments, localPath, sender, interval, fetch, ready, true)
}

func runAutoAssignSender(ctx context.Context, cfg app.Config, assignments []smokeping.SenderAssignment, localPath, sender string, interval time.Duration,
	fetch func(context.Context) ([]smokeping.SenderAssignment, error), ready func()) error {
	return runAutomaticSender(ctx, cfg, assignments, localPath, sender, interval, fetch, ready, false)
}

func localAssignments(assignments []smokeping.SenderAssignment) []smokeping.SenderAssignment {
	result := make([]smokeping.SenderAssignment, len(assignments))
	for i, assignment := range assignments {
		result[i] = smokeping.SenderAssignment{Path: assignment.Path, Pings: assignment.Pings}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Path < result[j].Path })
	return result
}

func runAutomaticSender(ctx context.Context, cfg app.Config, assignments []smokeping.SenderAssignment, localPath, sender string, interval time.Duration,
	fetch func(context.Context) ([]smokeping.SenderAssignment, error), ready func(), remoteConfig bool) error {
	if !remoteConfig {
		assignments = localAssignments(assignments)
	}
	for {
		runCtx, cancel := context.WithCancel(ctx)
		updates := make(chan senderUpdate, 1)
		watcherDone := make(chan struct{})
		go func() {
			defer close(watcherDone)
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-runCtx.Done():
					return
				case <-ticker.C:
				}
				next, err := fetch(runCtx)
				if err != nil {
					if runCtx.Err() == nil {
						logging.Printf("ashtray.smokeping.slave", "WARNING", "sender configuration refresh failed: %v", err)
					}
					continue
				}
				if !remoteConfig {
					next = localAssignments(next)
				}
				if reflect.DeepEqual(next, assignments) {
					continue
				}
				var candidate app.Config
				if remoteConfig {
					candidate, err = app.LoadSmokePingSenderBootstrap(cfg.RuntimeDir, localPath, sender, next)
				} else {
					candidate, err = app.LoadSmokePingSenderAssignments(cfg.RuntimeDir, localPath, sender, next)
				}
				if err == nil {
					configureSmokeSender(&candidate, cfg.SmokeSlave.MasterURL, sender, cfg.SmokeSlave.SecretFile)
					candidate.SmokeSlave.AllowProtocol2HTTP = cfg.SmokeSlave.AllowProtocol2HTTP
					err = app.PreflightProbes(runCtx, candidate)
				}
				if err == nil {
					_, err = smokeping.NewSlaveOutput(runCtx, *candidate.SmokeSlave)
				}
				if err != nil {
					logging.Printf("ashtray.smokeping.slave", "WARNING", "sender configuration refresh rejected: %v", err)
					continue
				}
				updates <- senderUpdate{config: candidate, assignments: next}
				cancel()
				return
			}
		}()
		runReady := ready
		err := app.RunReady(runCtx, nil, cfg, func() {
			if runReady != nil {
				runReady()
				ready = nil
			}
		})
		cancel()
		<-watcherDone
		if err != nil || ctx.Err() != nil {
			return err
		}
		select {
		case update := <-updates:
			if _, err := smokeping.NewSlaveOutput(ctx, *update.config.SmokeSlave); err != nil {
				logging.Printf("ashtray.smokeping.slave", "WARNING", "sender configuration changed during shutdown and was rejected: %v", err)
				continue
			}
			cfg, assignments = update.config, update.assignments
			logging.Printf("ashtray.smokeping.slave", "INFO", "applied updated sender configuration")
		default:
			return fmt.Errorf("sender stopped without a configuration update")
		}
	}
}
