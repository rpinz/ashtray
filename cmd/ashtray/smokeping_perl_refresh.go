package main

import (
	"context"
	"fmt"
	"time"

	"github.com/rpinz/ashtray/internal/app"
	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/smokeping"
)

type perlSenderUpdate struct {
	config app.Config
	remote smokeping.PerlSenderConfiguration
}

func runPerlConfigSender(ctx context.Context, cfg app.Config, remote smokeping.PerlSenderConfiguration, localPath, sender string,
	interval time.Duration, fetch func(context.Context, int64) (*smokeping.PerlSenderConfiguration, error), ready func()) error {
	for {
		runCtx, cancel := context.WithCancel(ctx)
		updates := make(chan perlSenderUpdate, 1)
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
				next, err := fetch(runCtx, remote.Generation)
				if err != nil {
					if runCtx.Err() == nil {
						logging.Printf("ashtray.smokeping.slave", "WARNING", "Perl sender configuration refresh failed: %v", err)
					}
					continue
				}
				if next == nil {
					continue
				}
				if next.Generation <= remote.Generation {
					logging.Printf("ashtray.smokeping.slave", "WARNING", "Perl sender configuration refresh rejected: stale generation")
					continue
				}
				candidate, err := app.LoadSmokePingPerlSenderConfiguration(cfg.RuntimeDir, localPath, sender, *next)
				if err == nil {
					configureSmokeSender(&candidate, cfg.SmokeSlave.MasterURL, sender, cfg.SmokeSlave.SecretFile)
					candidate.SmokeSlave.AllowProtocol2HTTP = cfg.SmokeSlave.AllowProtocol2HTTP
					err = app.PreflightProbes(runCtx, candidate)
				}
				if err == nil {
					_, err = smokeping.NewSlaveOutput(runCtx, *candidate.SmokeSlave)
				}
				if err != nil {
					logging.Printf("ashtray.smokeping.slave", "WARNING", "Perl sender configuration refresh rejected: %v", err)
					continue
				}
				updates <- perlSenderUpdate{config: candidate, remote: *next}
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
			output, err := smokeping.NewSlaveOutput(ctx, *update.config.SmokeSlave)
			if err == nil {
				err = output.AcceptPerlSenderConfig(update.remote)
			}
			if err != nil {
				logging.Printf("ashtray.smokeping.slave", "WARNING", "Perl sender configuration changed during shutdown and was rejected: %v", err)
				continue
			}
			cfg, remote = update.config, update.remote
			logging.Printf("ashtray.smokeping.slave", "INFO", "applied updated Perl sender configuration")
		default:
			return fmt.Errorf("sender stopped without a configuration update")
		}
	}
}
