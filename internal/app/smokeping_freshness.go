package app

import (
	"fmt"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func senderFreshness(cfg Config, source, sender string, now time.Time) (*smokeping.SenderFreshness, error) {
	var step time.Duration
	if cfg.SmokeSerialSchedule != nil {
		step = cfg.SmokeSerialSchedule.Step
	} else if probe := smokeSenderProbeConfig(cfg, source, sender); probe != nil && probe.Step > 0 {
		step = time.Duration(probe.Step) * time.Second
	} else if schedule, ok := cfg.SmokeSchedules[source]; ok {
		step = schedule.Step
	} else if store, ok := cfg.SmokeRRD["rrd_"+source]; ok {
		step = time.Duration(store.Step) * time.Second
	}
	var freshness *smokeping.SenderFreshness
	var err error
	if cfg.SmokeSenderStaleAfter == 0 {
		freshness, err = smokeping.NewSenderFreshness(now, step)
	} else {
		freshness, err = smokeping.NewSenderFreshnessWithThreshold(now, step, cfg.SmokeSenderStaleAfter)
	}
	if err != nil {
		return nil, fmt.Errorf("sender %q target %q freshness: %w", sender, source, err)
	}
	return freshness, nil
}
