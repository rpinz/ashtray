package smokeping

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

type comparison struct {
	op    string
	value float64
}

type patternTerm struct {
	special string
	first   comparison
	second  *comparison
}

// Pattern is a bounded SmokePing loss or RTT comparison sequence.
type Pattern struct {
	segments [][]patternTerm
	gaps     []int
	minimum  int
	maximum  int
}

// AlertValue represents a numeric, unknown, or startup value in an alert history.
type AlertValue struct {
	Value   float64
	Unknown bool
	Startup bool
}

var alertTerm = regexp.MustCompile(`^(==|!=|<=|>=|<|>)([0-9]+(?:\.[0-9]*)?|U|S|\*)(%?)(?:(<=|>=|<|>)([0-9]+(?:\.[0-9]*)?)(%?))?$`)
var alertGap = regexp.MustCompile(`^\*([1-9][0-9]*)\*$`)

// CompilePattern accepts bounded SmokePing comparison patterns.
func CompilePattern(kind, input string) (Pattern, error) {
	if kind != "loss" && kind != "rtt" {
		return Pattern{}, fmt.Errorf("unsupported alert type %q", kind)
	}
	parts := strings.Split(input, ",")
	if len(parts) == 0 || len(parts) > 1000 {
		return Pattern{}, fmt.Errorf("alert pattern must contain 1-1000 comparisons")
	}
	result := Pattern{segments: [][]patternTerm{{}}}
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if gap := alertGap.FindStringSubmatch(part); gap != nil {
			count, err := strconv.Atoi(gap[1])
			if err != nil || count > 64 || len(result.gaps) >= 2 || i == 0 || i == len(parts)-1 || len(result.segments[len(result.segments)-1]) == 0 {
				return Pattern{}, fmt.Errorf("unsupported alert gap %q", part)
			}
			result.gaps = append(result.gaps, count)
			result.maximum += count
			result.segments = append(result.segments, nil)
			continue
		}
		match := alertTerm.FindStringSubmatch(part)
		if match == nil {
			return Pattern{}, fmt.Errorf("unsupported alert pattern term %q", part)
		}
		term := patternTerm{}
		op, value, suffix := match[1], match[2], match[3]
		if value == "U" || value == "S" || value == "*" {
			if suffix != "" || match[4] != "" || (value == "U" && op != "==" && op != "!=") || (value != "U" && op != "==") {
				return Pattern{}, fmt.Errorf("invalid alert pattern term %q", part)
			}
			term.special = op + value
		} else {
			if (kind == "loss" && suffix != "%") || (kind == "rtt" && suffix != "") ||
				(match[4] != "" && ((kind == "loss" && match[6] != "%") || (kind == "rtt" && match[6] != ""))) {
				return Pattern{}, fmt.Errorf("invalid alert units in %q", part)
			}
			v, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsInf(v, 0) {
				return Pattern{}, fmt.Errorf("invalid alert value %q", value)
			}
			term.first = comparison{op, v}
			if match[4] != "" {
				v, err = strconv.ParseFloat(match[5], 64)
				if err != nil || math.IsInf(v, 0) {
					return Pattern{}, fmt.Errorf("invalid alert value %q", match[5])
				}
				term.second = &comparison{match[4], v}
			}
		}
		result.segments[len(result.segments)-1] = append(result.segments[len(result.segments)-1], term)
		result.minimum++
		result.maximum++
		if result.maximum > 1000 {
			return Pattern{}, fmt.Errorf("alert pattern history exceeds 1000 samples")
		}
	}
	return result, nil
}

func (p Pattern) Length() int { return p.maximum }

func (c comparison) matches(value float64) bool {
	switch c.op {
	case "==":
		return value == c.value
	case "!=":
		return value != c.value
	case "<":
		return value < c.value
	case "<=":
		return value <= c.value
	case ">":
		return value > c.value
	case ">=":
		return value >= c.value
	}
	return false
}

func matchTerms(terms []patternTerm, values []AlertValue, start int) bool {
	for i, term := range terms {
		value := AlertValue{Unknown: true}
		if index := start + i; index >= 0 && index < len(values) {
			value = values[index]
		}
		switch term.special {
		case "==*":
			continue
		case "==U":
			if value.Unknown {
				continue
			}
		case "!=U":
			if !value.Unknown {
				continue
			}
		case "==S":
			if value.Startup {
				continue
			}
		default:
			if !value.Unknown && !value.Startup && !math.IsNaN(value.Value) && !math.IsInf(value.Value, 0) &&
				term.first.matches(value.Value) && (term.second == nil || term.second.matches(value.Value)) {
				continue
			}
		}
		return false
	}
	return true
}

// Match examines values from oldest to newest using SmokePing's gap semantics.
func (p Pattern) Match(values []AlertValue) bool {
	if p.minimum == 0 || len(values) < p.minimum {
		return false
	}
	starts := make([]int, len(p.segments))
	for i := 1; i < len(starts); i++ {
		starts[i] = starts[i-1] + len(p.segments[i-1])
	}
	// SmokePing nests gap loops from newest to oldest and checks their
	// bounds after each loop; preserving that order reproduces its edges.
	var evaluate func(int, int) (bool, bool)
	evaluate = func(level, offset int) (bool, bool) {
		if level < 0 {
			return matchTerms(p.segments[0], values, len(values)-p.minimum-offset), false
		}
		maxGap := minInt(len(values)-p.minimum, p.gaps[level])
		limit := minInt(p.maximum-offset, maxGap)
		i := 0
		for ; i < limit; i++ {
			match, fatal := evaluate(level-1, offset+i)
			if fatal {
				return false, true
			}
			if match {
				break
			}
		}
		if i >= minInt(p.maximum-offset-i, maxGap) {
			return false, true
		}
		return matchTerms(p.segments[level+1], values, len(values)-p.minimum+starts[level+1]-offset), false
	}
	matched, _ := evaluate(len(p.gaps)-1, 0)
	return matched
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
