package smokeping

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

// IRTTOptions contains the supported inherited target settings.
type IRTTOptions struct {
	Metric         string
	SampleInterval time.Duration
	DSCP           string
	Length         int
	LocalAddress   string
	IPVersion      string
	Fill           string
	ServerFill     string
}

func parseIRTTOptions(values map[string]string) (IRTTOptions, error) {
	o := IRTTOptions{Metric: "rtt", SampleInterval: time.Second}
	if metric, ok := values["metric"]; ok {
		o.Metric = metric
	}
	if value, ok := values["interval"]; ok {
		var err error
		fraction := strings.SplitN(value, ".", 2)
		if !secondsValue.MatchString(value) || (len(fraction) == 2 && len(fraction[1]) > 9) {
			return o, errors.New("invalid IRTT interval")
		}
		o.SampleInterval, err = time.ParseDuration(value + "s")
		if err != nil {
			return o, errors.New("invalid IRTT interval")
		}
	}
	o.DSCP, o.LocalAddress, o.IPVersion, o.Fill, o.ServerFill =
		values["dscp"], values["localaddr"], values["ipversion"], values["fill"], values["serverfill"]
	if value, ok := values["length"]; ok {
		length, err := strconv.Atoi(value)
		if err != nil || !digitsValue.MatchString(value) || length < 0 || length > 65507 {
			return o, errors.New("invalid IRTT length")
		}
		o.Length = length
	}
	return o, o.validate()
}

func validIRTTFill(value string) bool {
	if value == "" || value == "none" || value == "rand" || value == "pattern" {
		return true
	}
	if !strings.HasPrefix(value, "pattern:") {
		return false
	}
	pattern := strings.TrimPrefix(value, "pattern:")
	if len(pattern) == 0 || len(pattern) > 256 || len(pattern)%2 != 0 {
		return false
	}
	for _, c := range pattern {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return false
		}
	}
	return true
}

func (o IRTTOptions) validate() error {
	switch o.Metric {
	case "rtt", "send", "receive", "ipdv", "send_ipdv", "receive_ipdv":
	default:
		return errors.New("invalid IRTT metric")
	}
	if o.SampleInterval <= 0 || o.SampleInterval > 24*time.Hour {
		return errors.New("IRTT interval must be between 1ns and 86400s")
	}
	if o.DSCP != "" {
		n, err := strconv.ParseUint(o.DSCP, 0, 8)
		if err != nil || n > 255 || !irttDSCP.MatchString(o.DSCP) {
			return errors.New("invalid IRTT dscp")
		}
	}
	if o.Length < 0 || o.Length > 65507 || (o.IPVersion != "" && o.IPVersion != "4" && o.IPVersion != "6") ||
		len(o.LocalAddress) > 255 || strings.ContainsAny(o.LocalAddress, " \t\r\n\x00") ||
		!validIRTTFill(o.Fill) || !validIRTTFill(o.ServerFill) {
		return errors.New("invalid IRTT target options")
	}
	return nil
}

// IRTTProbe invokes one irtt client per target and measurement cycle.
type IRTTProbe struct {
	Name, Command, Host string
	Count               int
	Interval            time.Duration
	Options             IRTTOptions
}

var irttVersion = regexp.MustCompile(`irtt version: ([0-9]+)\.([0-9]+)\.([0-9]+)`)
var irttDSCP = regexp.MustCompile(`^([0-9]+|0x[0-9a-fA-F]{1,2})$`)

// CheckVersion validates the client version required by the SmokePing probe.
func (p IRTTProbe) CheckVersion(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := probe.NewCommand(ctx, p.Command, "version")
	var stdout, stderr boundedOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := probe.RunCommand(ctx, cmd)
	if probe.HasCleanupError(err) {
		return err
	}
	if ctx.Err() != nil {
		return fmt.Errorf("irtt version: %w", ctx.Err())
	}
	if stdout.overflow || stderr.overflow {
		return errors.New("irtt version output exceeds 16 MiB")
	}
	if err != nil {
		return fmt.Errorf("irtt version failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	match := irttVersion.FindStringSubmatch(stdout.String())
	if match == nil {
		return errors.New("irtt version has unexpected output")
	}
	major, majorErr := strconv.ParseUint(match[1], 10, 64)
	minor, minorErr := strconv.ParseUint(match[2], 10, 64)
	if majorErr != nil || minorErr != nil {
		return errors.New("irtt version is invalid")
	}
	if major == 0 && minor < 9 {
		return fmt.Errorf("unsupported irtt version %s.%s.%s", match[1], match[2], match[3])
	}
	return nil
}

func (p IRTTProbe) validate() error {
	if p.Name == "" || p.Command == "" || p.Host == "" || strings.HasPrefix(p.Host, "-") ||
		strings.ContainsAny(p.Host, " \t\r\n\x00/") || p.Count < 1 || p.Count > 1000 || p.Interval <= 0 {
		return errors.New("invalid SmokePing IRTT probe")
	}
	return p.Options.validate()
}

func irttSeconds(d time.Duration) string {
	seconds := strconv.FormatInt(int64(d/time.Second), 10)
	if fraction := d % time.Second; fraction != 0 {
		seconds += "." + strings.TrimRight(fmt.Sprintf("%09d", fraction), "0")
	}
	return seconds + "s"
}

// Once performs one IRTT measurement and returns SmokePing-compatible samples.
func (p IRTTProbe) Once(ctx context.Context) (message.Message, error) {
	if err := p.validate(); err != nil {
		return message.Message{}, err
	}
	clock := "monotonic"
	if strings.Contains(p.Options.Metric, "send") || strings.Contains(p.Options.Metric, "receive") {
		clock = "wall"
	}
	args := []string{"client", "-i", irttSeconds(p.Options.SampleInterval), "-d", irttSeconds(p.Options.SampleInterval * time.Duration(p.Count)),
		"-Q", "--clock=" + clock, "--tstamp=midpoint", "--stats=none", "-o", "-"}
	if p.Options.Length != 0 {
		args = append(args, "-l", strconv.Itoa(p.Options.Length))
	}
	if p.Options.DSCP != "" && p.Options.DSCP != "0" {
		args = append(args, "--dscp="+p.Options.DSCP)
	}
	if p.Options.Fill != "" {
		args = append(args, "--fill="+p.Options.Fill)
	}
	if p.Options.ServerFill != "" {
		args = append(args, "--sfill="+p.Options.ServerFill)
	}
	if p.Options.LocalAddress != "" {
		args = append(args, "--local="+p.Options.LocalAddress)
	}
	if p.Options.IPVersion != "" {
		args = append(args, "-"+p.Options.IPVersion)
	}
	args = append(args, p.Host)
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	cycle, cancel := context.WithTimeout(ctx, time.Duration(p.Count*5+1)*time.Second)
	defer cancel()
	cmd := probe.NewCommand(cycle, p.Command, args...)
	var output, stderr boundedOutput
	cmd.Stdout, cmd.Stderr = &output, &stderr
	err := probe.RunCommand(cycle, cmd)
	if probe.HasCleanupError(err) {
		return message.Message{}, err
	}
	if ctx.Err() != nil {
		return message.Message{}, ctx.Err()
	}
	if cycle.Err() != nil {
		return message.Message{}, fmt.Errorf("irtt client timeout: %w", cycle.Err())
	}
	if output.overflow || stderr.overflow {
		return message.Message{}, errors.New("irtt output exceeds 16 MiB")
	}
	if err != nil {
		return message.Message{}, fmt.Errorf("irtt client failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	values, err := irttSamples(output.Bytes(), p.Options.Metric, p.Count)
	if err != nil {
		return message.Message{}, err
	}
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

func irttSamples(output []byte, metric string, count int) ([]float64, error) {
	var result struct {
		RoundTrips []struct {
			Lost  *string                    `json:"lost"`
			Delay map[string]json.RawMessage `json:"delay"`
			IPDV  map[string]json.RawMessage `json:"ipdv"`
		} `json:"round_trips"`
	}
	if err := json.Unmarshal(output, &result); err != nil || result.RoundTrips == nil {
		return nil, errors.New("invalid irtt JSON round_trips")
	}
	values := make([]float64, 0, count)
	for _, rt := range result.RoundTrips {
		if rt.Lost == nil {
			return nil, errors.New("invalid irtt JSON lost value")
		}
		if *rt.Lost != "false" {
			continue
		}
		field := metric
		source := rt.Delay
		if strings.Contains(metric, "ipdv") {
			source = rt.IPDV
			field = strings.TrimSuffix(metric, "_ipdv")
			if metric == "ipdv" {
				field = "rtt"
			}
		}
		raw := source[field]
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		text := string(raw)
		if raw[0] == '"' {
			if err := json.Unmarshal(raw, &text); err != nil {
				return nil, errors.New("invalid irtt sample")
			}
		}
		ns, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsNaN(ns) || math.IsInf(ns, 0) {
			continue
		}
		if sourceIsDelay := !strings.Contains(metric, "ipdv"); sourceIsDelay && ns < 0 {
			ns = 0
		}
		values = append(values, math.Abs(ns)/1e6)
		if len(values) > count {
			return nil, errors.New("irtt returned too many samples")
		}
	}
	sort.Float64s(values)
	if strings.Contains(metric, "ipdv") && len(values) > 0 {
		if len(values) >= count {
			return nil, errors.New("irtt returned too many samples")
		}
		mid := len(values) / 2
		median := values[mid]
		if len(values)%2 == 0 {
			median = values[mid-1]/2 + values[mid]/2
		}
		values = append(values, median)
		sort.Float64s(values)
	}
	return values, nil
}

// Run repeatedly measures and emits IRTT results.
func (p IRTTProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	if err := p.validate(); err != nil {
		return err
	}
	return probe.RunTimed(ctx, p.Interval, p.Once, emit)
}
