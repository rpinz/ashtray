package rrd

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// LastRaw reads the last submitted values, not consolidated archive averages.
func (o *SmokeOutput) LastRaw(ctx context.Context, filename string) (int64, []string, bool, error) {
	if !filepath.IsAbs(filename) {
		filename = filepath.Join(o.config.BaseDir, filename)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	info, exists, err := o.existingSmokeInfo(ctx, filename)
	if err != nil || !exists {
		return 0, nil, exists, err
	}
	timestamp, err := smokeLastTimestamp(info, filename)
	if err != nil {
		return 0, nil, false, err
	}
	properties := make(map[string]string)
	for _, line := range strings.Split(info, "\n") {
		if key, value, ok := strings.Cut(line, " = "); ok {
			properties[key] = value
		}
	}
	values := make([]string, o.config.Pings+3)
	for i, name := range smokeNames(o.config.Pings) {
		value, err := strconv.Unquote(properties["ds["+name+"].last_ds"])
		if err != nil {
			return 0, nil, false, fmt.Errorf("RRD %q: invalid last value for %q", filename, name)
		}
		values[i] = value
	}
	if err := o.validateRaw(timestamp, values); err != nil {
		return 0, nil, false, fmt.Errorf("RRD %q: %w", filename, err)
	}
	return timestamp, values, true, nil
}
