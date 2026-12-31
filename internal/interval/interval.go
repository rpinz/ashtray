// Package interval parses Ashtray interval strings.
package interval

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Parse parses compound durations using ms, s, m, h and d.
func Parse(value string) (time.Duration, error) {
	rest := strings.TrimSpace(value)
	if rest == "" {
		return 0, fmt.Errorf("invalid interval %q", value)
	}
	var seconds float64
	for rest != "" {
		i := 0
		for i < len(rest) && ((rest[i] >= '0' && rest[i] <= '9') || rest[i] == '.') {
			i++
		}
		if i == 0 {
			return 0, fmt.Errorf("invalid interval %q", value)
		}
		n, err := strconv.ParseFloat(rest[:i], 64)
		if err != nil {
			return 0, fmt.Errorf("invalid interval %q", value)
		}
		rest = rest[i:]
		i = 0
		for i < len(rest) && unicode.IsLetter(rune(rest[i])) {
			i++
		}
		unit := rest[:i]
		rest = rest[i:]
		switch unit {
		case "ms":
			seconds += n / 1000
		case "s":
			seconds += n
		case "m":
			seconds += n * 60
		case "h":
			seconds += n * 3600
		case "d":
			seconds += n * 86400
		default:
			return 0, fmt.Errorf("invalid interval unit %q", unit)
		}
	}
	if seconds < 0 || seconds >= float64(math.MaxInt64)/float64(time.Second) {
		return 0, fmt.Errorf("invalid interval %q", value)
	}
	duration := time.Duration(seconds * float64(time.Second))
	if seconds > 0 && duration == 0 {
		return 0, fmt.Errorf("interval %q is too short", value)
	}
	return duration, nil
}
