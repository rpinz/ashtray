package smokeping

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Matcher implements selected native stateful SmokePing matchers.
type Matcher struct {
	kind                   string
	raise, clear           int
	raiseSteps, clearSteps int
	old, current           int
	differenceMillis       float64
	comparator             string
	ratio                  float64
	rising, falling        float64
	skip, fast             int
}

func CompileMatcher(input string) (*Matcher, error) {
	name, rest, ok := strings.Cut(input, "(")
	if !ok || !strings.HasSuffix(rest, ")") {
		return nil, fmt.Errorf("invalid matcher %q", input)
	}
	name = strings.TrimSpace(name)
	if name == "Median" {
		return compileMedianMatcher(strings.TrimSuffix(rest, ")"))
	}
	if name == "Avgratio" || name == "Medratio" {
		return compileRatioMatcher(name, strings.TrimSuffix(rest, ")"))
	}
	if name == "ExpLoss" {
		return compileExpLossMatcher(strings.TrimSuffix(rest, ")"))
	}
	params := make(map[string]int)
	for _, field := range strings.Split(strings.TrimSuffix(rest, ")"), ",") {
		key, value, ok := strings.Cut(field, "=>")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		n, err := strconv.Atoi(value)
		if !ok || !digitsValue.MatchString(value) || err != nil || n > 1_000_000_000 {
			return nil, fmt.Errorf("invalid matcher parameter %q", field)
		}
		if _, exists := params[key]; exists {
			return nil, fmt.Errorf("duplicate matcher parameter %q", key)
		}
		params[key] = n
	}
	m := &Matcher{kind: name}
	switch name {
	case "CheckLoss", "CheckLatency":
		l, hasL := params["l"]
		x, hasX := params["x"]
		if len(params) != 2 || !hasL || !hasX || x < 1 || x > 1000 {
			return nil, fmt.Errorf("invalid %s parameters", name)
		}
		m.raise, m.clear, m.raiseSteps, m.clearSteps = l, l, x, x
	case "ConsecutiveLoss":
		raise, hasRaise := params["pctlossraise"]
		clear, hasClear := params["pctlossclear"]
		raiseSteps, hasRaiseSteps := params["stepsraise"]
		clearSteps, hasClearSteps := params["stepsclear"]
		if len(params) != 4 || !hasRaise || !hasClear || !hasRaiseSteps || !hasClearSteps ||
			raiseSteps < 1 || raiseSteps > 1000 || clearSteps < 1 || clearSteps > 1000 {
			return nil, fmt.Errorf("invalid %s parameters", name)
		}
		m.raise, m.clear, m.raiseSteps, m.clearSteps = raise, clear, raiseSteps, clearSteps
	default:
		return nil, fmt.Errorf("unsupported matcher %q", name)
	}
	return m, nil
}

func compileRatioMatcher(name, input string) (*Matcher, error) {
	params := make(map[string]string)
	for _, field := range strings.Split(input, ",") {
		key, value, ok := strings.Cut(field, "=>")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || key == "" || value == "" {
			return nil, fmt.Errorf("invalid %s parameter %q", name, field)
		}
		if _, duplicate := params[key]; duplicate {
			return nil, fmt.Errorf("duplicate %s parameter %q", name, key)
		}
		params[key] = value
	}
	old, oldErr := strconv.Atoi(params["historic"])
	current, currentErr := strconv.Atoi(params["current"])
	percentage, percentErr := strconv.ParseFloat(params["percentage"], 64)
	op := params["comparator"]
	if len(op) >= 2 && ((op[0] == '\'' && op[len(op)-1] == '\'') || (op[0] == '"' && op[len(op)-1] == '"')) {
		op = op[1 : len(op)-1]
	}
	if len(params) != 4 || oldErr != nil || currentErr != nil || percentErr != nil ||
		!digitsValue.MatchString(params["historic"]) || !digitsValue.MatchString(params["current"]) ||
		!secondsValue.MatchString(params["percentage"]) || math.IsInf(percentage, 0) ||
		old < 1 || current < 1 || old > 1000 || current > 1000 || old+current > 1000 ||
		(op != "<" && op != "<=" && op != ">" && op != ">=" && op != "==") {
		return nil, fmt.Errorf("invalid %s parameters", name)
	}
	return &Matcher{kind: name, old: old, current: current, comparator: op, ratio: percentage / 100}, nil
}

func compileExpLossMatcher(input string) (*Matcher, error) {
	params := make(map[string]string)
	for _, field := range strings.Split(input, ",") {
		key, value, ok := strings.Cut(field, "=>")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || key == "" || value == "" {
			return nil, fmt.Errorf("invalid ExpLoss parameter %q", field)
		}
		if _, exists := params[key]; exists {
			return nil, fmt.Errorf("duplicate ExpLoss parameter %q", key)
		}
		switch key {
		case "hist", "rising", "falling", "skip", "fast":
			params[key] = value
		default:
			return nil, fmt.Errorf("unknown ExpLoss parameter %q", key)
		}
	}
	hist, err := strconv.Atoi(params["hist"])
	if err != nil || !digitsValue.MatchString(params["hist"]) || hist < 1 || hist > 1000 {
		return nil, fmt.Errorf("invalid ExpLoss history")
	}
	rising, err := strconv.ParseFloat(params["rising"], 64)
	if err != nil || !secondsValue.MatchString(params["rising"]) || math.IsInf(rising, 0) {
		return nil, fmt.Errorf("invalid ExpLoss rising threshold")
	}
	falling := rising
	if value, ok := params["falling"]; ok {
		falling, err = strconv.ParseFloat(value, 64)
		if err != nil || !secondsValue.MatchString(value) || math.IsInf(falling, 0) {
			return nil, fmt.Errorf("invalid ExpLoss falling threshold")
		}
	}
	counts := [2]int{}
	for i, key := range []string{"skip", "fast"} {
		if value, ok := params[key]; ok {
			n, err := strconv.Atoi(value)
			if err != nil || !digitsValue.MatchString(value) || n > 1000 {
				return nil, fmt.Errorf("invalid ExpLoss %s", key)
			}
			counts[i] = n
		}
	}
	return &Matcher{kind: "ExpLoss", old: hist, rising: rising, falling: falling, skip: counts[0], fast: counts[1]}, nil
}

func compileMedianMatcher(input string) (*Matcher, error) {
	params := make(map[string]string)
	for _, field := range strings.Split(input, ",") {
		key, value, ok := strings.Cut(field, "=>")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || key == "" || value == "" {
			return nil, fmt.Errorf("invalid Median parameter %q", field)
		}
		if _, duplicate := params[key]; duplicate {
			return nil, fmt.Errorf("duplicate Median parameter %q", key)
		}
		params[key] = value
	}
	old, oldErr := strconv.Atoi(params["old"])
	current, currentErr := strconv.Atoi(params["new"])
	diff, diffErr := strconv.ParseFloat(params["diff"], 64)
	if len(params) != 3 || oldErr != nil || currentErr != nil || diffErr != nil ||
		!digitsValue.MatchString(params["old"]) || !digitsValue.MatchString(params["new"]) ||
		!secondsValue.MatchString(params["diff"]) || old < 1 || current < 1 || old > 1000 || current > 1000 || old+current > 1000 ||
		math.IsInf(diff*1000, 0) {
		return nil, fmt.Errorf("invalid Median parameters")
	}
	return &Matcher{kind: "Median", old: old, current: current, differenceMillis: diff * 1000}, nil
}

func (m *Matcher) Length() int {
	if m.kind == "ExpLoss" {
		return m.old
	}
	if m.kind == "Median" || m.kind == "Avgratio" || m.kind == "Medratio" {
		return m.old + m.current
	}
	if m.raiseSteps > m.clearSteps {
		return m.raiseSteps
	}
	return m.clearSteps
}

func (m *Matcher) Match(loss, rtt []AlertValue, previous bool) bool {
	if m.kind == "ExpLoss" {
		return m.matchExpLoss(loss, previous)
	}
	if m.kind == "Median" {
		current := minInt(m.current, len(rtt))
		total := minInt(m.old+m.current, len(rtt))
		oldMedian := robustMedian(rtt[len(rtt)-total : len(rtt)-current])
		newMedian := robustMedian(rtt[len(rtt)-current:])
		return math.Abs(oldMedian-newMedian) > m.differenceMillis
	}
	if m.kind == "Avgratio" || m.kind == "Medratio" {
		total := m.old + m.current
		if len(rtt) < total || rtt[len(rtt)-total].Startup {
			return false
		}
		old := rtt[len(rtt)-total : len(rtt)-m.current]
		current := rtt[len(rtt)-m.current:]
		historicValue, currentValue := ratioStatistic(old, m.kind), ratioStatistic(current, m.kind)
		if historicValue == 0 || currentValue == 0 {
			return false
		}
		return comparison{op: m.comparator, value: m.ratio}.matches(currentValue / historicValue)
	}
	values := loss
	if m.kind == "CheckLatency" {
		values = rtt
	}

	steps, threshold := m.raiseSteps, m.raise
	if previous {
		steps, threshold = m.clearSteps, m.clear
	}
	if len(values) < steps {
		return previous
	}
	for _, value := range values[len(values)-steps:] {
		if value.Startup {
			return previous
		}
		n := value.Value
		if value.Unknown {
			n = 0
		}
		if (previous && n >= float64(threshold)) || (!previous && n < float64(threshold)) {
			return previous
		}
	}
	return !previous
}

func (m *Matcher) matchExpLoss(loss []AlertValue, previous bool) bool {
	if len(loss) <= m.skip+1 {
		return false
	}
	alpha := 1 - math.Pow(0.01, 1/float64(m.old))
	factor := 1 - alpha
	var result, sum float64
	var count, risingCount, fallingCount int
	for _, value := range loss {
		if value.Startup {
			continue
		}
		n := value.Value
		if value.Unknown {
			n = 0
		}
		result = factor*result + alpha*n
		sum += n
		count++
		if n >= m.rising {
			risingCount++
		} else {
			risingCount = 0
		}
		if n <= m.falling {
			fallingCount++
		} else {
			fallingCount = 0
		}
	}
	if count == 0 {
		return false
	}
	if m.fast != 0 {
		if risingCount >= m.fast {
			return true
		}
		if fallingCount >= m.fast {
			return false
		}
	}
	result += sum / float64(count) * math.Pow(factor, float64(count))
	return result >= m.rising || (previous && result >= m.falling)
}

func robustMedian(values []AlertValue) float64 {
	var numbers []float64
	for _, value := range values {
		if !value.Unknown && !value.Startup {
			numbers = append(numbers, value.Value)
		}
	}
	if len(numbers) == 0 {
		return 0
	}
	sort.Float64s(numbers)
	middle := len(numbers) / 2
	if len(numbers)%2 != 0 {
		return numbers[middle]
	}
	return (numbers[middle-1] + numbers[middle]) / 2
}

func ratioStatistic(values []AlertValue, kind string) float64 {
	if kind == "Avgratio" {
		var sum float64
		count := 0
		for _, value := range values {
			if !value.Unknown {
				sum += value.Value
				count++
			}
		}
		if count == 0 {
			return 0
		}
		return sum / float64(count)
	}
	numbers := make([]float64, len(values))
	for i, value := range values {
		if !value.Unknown && !value.Startup {
			numbers[i] = value.Value
		}
	}
	sort.Float64s(numbers)
	return numbers[len(numbers)/2]
}
