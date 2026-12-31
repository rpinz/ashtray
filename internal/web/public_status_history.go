package web

import (
	"context"
	"math"
	"time"
)

var publicHistorySlots = make(chan struct{}, 2)

// PublicSmokeHistory returns only measurements for the caller-selected native
// source and host. The caller is responsible for enforcing its allowlist.
func (d *Dashboard) PublicSmokeHistory(ctx context.Context, source, host string, now time.Time, maxGap time.Duration) ([]PublicStatusPoint, bool) {
	d.mu.RLock()
	fetch, enabled := d.smokePlotHistory, d.smokeSources[source]
	live := d.targets[targetKey{source: source, host: host}]
	if len(live) > 2048 {
		live = live[len(live)-2048:]
	}
	live = append([]sample(nil), live...)
	d.mu.RUnlock()
	if enabled && fetch != nil && ctx.Err() == nil {
		select {
		case publicHistorySlots <- struct{}{}:
			type fetchResult struct {
				series SmokeHistorySeries
				err    error
			}
			fetchCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			results := make(chan fetchResult, 1)
			go func() {
				series, err := fetch(fetchCtx, source, host, "-1d", now.Unix(), map[string]any{"host": host}, 480)
				results <- fetchResult{series: series, err: err}
				<-publicHistorySlots
			}()
			var result fetchResult
			select {
			case result = <-results:
			case <-fetchCtx.Done():
				result.err = fetchCtx.Err()
			}
			cancel()
			series, err := result.series, result.err
			if err == nil && series.Step > 0 && len(series.Points) <= 2048 &&
				series.From <= now.Add(-24*time.Hour).Unix()+series.Step && series.Until >= now.Unix()-series.Step {
				points := make([]PublicStatusPoint, 0, len(series.Points))
				stamp := series.From
				valid := true
				hasData := false
				partial := false
				for _, item := range series.Points {
					if stamp > math.MaxInt64-series.Step {
						valid = false
						break
					}
					stamp += series.Step
					if stamp > series.Until {
						valid = false
						break
					}
					point := PublicStatusPoint{Time: time.Unix(stamp, 0)}
					if !math.IsNaN(item.Median) && !math.IsInf(item.Median, 0) && item.Median >= 0 {
						median := item.Median
						point.LatencyMS = &median
						hasData = true
					}
					if !math.IsNaN(item.Loss) && !math.IsInf(item.Loss, 0) && item.Loss >= 0 && item.Loss <= 1 {
						loss := item.Loss * 100
						point.LossPC = &loss
						hasData = true
					}
					if point.LatencyMS == nil && point.LossPC == nil {
						partial = true
					}
					points = append(points, point)
				}
				if valid && hasData {
					return points, partial
				}
			}
		default:
		}
	}
	points := make([]PublicStatusPoint, 0, len(live))
	for _, item := range live {
		stamp := time.Unix(0, int64(item.ts*float64(time.Second)))
		if stamp.Before(now.Add(-24*time.Hour)) || stamp.After(now) {
			continue
		}
		if len(points) > 0 && maxGap > 0 && stamp.Sub(points[len(points)-1].Time) >= maxGap {
			points = append(points, PublicStatusPoint{Time: points[len(points)-1].Time.Add(time.Nanosecond)})
		}
		point := PublicStatusPoint{Time: stamp}
		if median, ok := groupValue(item, "", "median"); ok && median >= 0 && !math.IsNaN(median) && !math.IsInf(median, 0) {
			point.LatencyMS = &median
		}
		if !math.IsNaN(item.loss) && !math.IsInf(item.loss, 0) && item.loss >= 0 && item.loss <= 1 {
			loss := item.loss * 100
			point.LossPC = &loss
		}
		points = append(points, point)
	}
	if len(points) > 2048 {
		points = points[len(points)-2048:]
	}
	return points, true
}
