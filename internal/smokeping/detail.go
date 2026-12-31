package smokeping

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

// DetailRange describes a native detail graph's label and age.
type DetailRange struct {
	Label, Range string
}

type DetailLossColor struct {
	Threshold float64
	Color     [3]byte
	Label     string
}

type DetailUptimeColor struct {
	Threshold float64
	Color     [3]byte
	Label     string
}

var detailRangePattern = regexp.MustCompile(`^([0-9]+)([smhdwy])$`)
var detailRowPattern = regexp.MustCompile(`^(?:"([^"]+)"|([^"\s]+))\s+([0-9]+[smhdwy])$`)
var detailLossColorRowPattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s+([0-9a-f]{6})\s+(?:"([^"]+)"|([^"\s]+))$`)

// ParseDetailRange accepts a bounded subset of SmokePing graph ages.
func ParseDetailRange(value string) (time.Duration, error) {
	match := detailRangePattern.FindStringSubmatch(value)
	if match == nil {
		return 0, fmt.Errorf("invalid detail range %q", value)
	}
	multipliers := map[string]int64{"s": 1, "m": 60, "h": 3600, "d": 86400, "w": 604800, "y": 31536000}
	n, err := strconv.ParseInt(match[1], 10, 64)
	multiplier := multipliers[match[2]]
	const maxSeconds = int64(10 * 365 * 86400)
	if err != nil || n <= 0 || n > maxSeconds/multiplier {
		return 0, fmt.Errorf("detail range %q must be between 1 second and 10 years", value)
	}
	return time.Duration(n*multiplier) * time.Second, nil
}
