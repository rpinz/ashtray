package smokeping

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

// NFSpingProbe invokes the native SmokePing NFSping probe executable.
type NFSpingProbe struct {
	Name, Command, Host               string
	Count, MinIntervalMillis          int
	HostIntervalMillis, TimeoutMillis *int
	Interval                          time.Duration
	BlazeMode, TCP                    bool
}

var nfsCalibration = regexp.MustCompile(`([0-9.]+)\sms\s+[^\n]*\n[^\n]*\n[^\n]*:\s+([0-9.]+)`)
var nfsResultLine = regexp.MustCompile(`^\S+\s+:\s+[-\d.]`)

func (p NFSpingProbe) validate() error {
	if p.Name == "" || p.Command == "" || p.Host == "" || strings.HasPrefix(p.Host, "-") ||
		strings.ContainsAny(p.Host, " \t\r\n/") || p.Count < 1 || p.Count > 1000 || p.Interval <= 0 ||
		p.MinIntervalMillis < 0 || (p.HostIntervalMillis != nil && *p.HostIntervalMillis < 0) ||
		(p.TimeoutMillis != nil && *p.TimeoutMillis < 0) {
		return errors.New("invalid SmokePing NFSping probe")
	}
	return nil
}

func (p NFSpingProbe) calibration(ctx context.Context) (float64, error) {
	cmd := probe.NewCommand(ctx, p.Command, "-C", "1", "localhost")
	var output boundedOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	err := probe.RunCommand(ctx, cmd)
	if probe.HasCleanupError(err) {
		return 0, err
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if output.overflow {
		return 0, errors.New("NFSping calibration output exceeds 16 MiB")
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return 0, fmt.Errorf("NFSping calibration: %w", err)
		}
	}
	match := nfsCalibration.FindStringSubmatch(output.String())
	if match == nil {
		logging.Printf("ashtray.smokeping.nfsping", "WARNING", "probe %q: assuming NFSping reports milliseconds", p.Name)
		return 1000, nil
	}
	first, err1 := strconv.ParseFloat(match[1], 64)
	second, err2 := strconv.ParseFloat(match[2], 64)
	if err1 == nil && first == 0 {
		logging.Printf("ashtray.smokeping.nfsping", "WARNING", "probe %q: assuming NFSping reports milliseconds", p.Name)
		return 1000, nil
	}
	factor := 1000 * second / first
	if err1 != nil || err2 != nil || first <= 0 || factor <= 0 || math.IsInf(factor, 0) || math.IsNaN(factor) {
		return 0, errors.New("invalid NFSping calibration")
	}
	return factor, nil
}

// Once calibrates and performs one measurement.
func (p NFSpingProbe) Once(ctx context.Context) (message.Message, error) {
	if err := p.validate(); err != nil {
		return message.Message{}, err
	}
	factor, err := p.calibration(ctx)
	if err != nil {
		return message.Message{}, err
	}
	return p.once(ctx, factor)
}

func (p NFSpingProbe) once(ctx context.Context, factor float64) (message.Message, error) {
	count := p.Count
	if p.BlazeMode {
		count++
	}
	args := []string{"-C", strconv.Itoa(count), "-q"}
	if p.TimeoutMillis != nil {
		args = append(args, "-t"+strconv.Itoa(*p.TimeoutMillis))
	}
	args = append(args, "-i"+strconv.Itoa(p.MinIntervalMillis))
	if p.HostIntervalMillis != nil {
		args = append(args, "-p"+strconv.Itoa(*p.HostIntervalMillis))
	}
	if p.TCP {
		args = append(args, "-T")
	}
	args = append(args, p.Host)
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	cmd := probe.NewCommand(ctx, p.Command, args...)
	var stdout, stderr boundedOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := probe.RunCommand(ctx, cmd)
	if probe.HasCleanupError(err) {
		return message.Message{}, err
	}
	if ctx.Err() != nil {
		return message.Message{}, ctx.Err()
	}
	if stdout.overflow || stderr.overflow {
		return message.Message{}, errors.New("NFSping output exceeds 16 MiB")
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return message.Message{}, fmt.Errorf("NFSping failed: %w: %s", err, strings.TrimSpace(stderr.String()))
		}
		logging.Printf("ashtray.smokeping.nfsping", "WARNING", "probe %q: NFSping failed: %v: %s", p.Name, err, strings.TrimSpace(stderr.String()))
	}
	values := []float64{}
	for _, line := range strings.Split(stderr.String(), "\n") {
		if !nfsResultLine.MatchString(line) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[1] != ":" {
			continue
		}
		fields = fields[2:]
		if p.BlazeMode {
			fields = fields[1:]
		}
		values = values[:0]
		for _, field := range fields {
			if len(field) == 0 || field[0] < '0' || field[0] > '9' {
				continue
			}
			n, err := strconv.ParseFloat(field, 64)
			millis := n / factor * 1000
			if err != nil || math.IsNaN(millis) || math.IsInf(millis, 0) {
				return message.Message{}, fmt.Errorf("invalid NFSping sample %q", field)
			}
			values = append(values, millis)
		}
	}
	if len(values) > p.Count {
		return message.Message{}, errors.New("NFSping returned too many samples")
	}
	sort.Float64s(values)
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

// Run calibrates once before repeatedly measuring.
func (p NFSpingProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	if err := p.validate(); err != nil {
		return err
	}
	factor, err := p.calibration(ctx)
	if err != nil {
		return err
	}
	return probe.RunTimed(ctx, p.Interval, func(ctx context.Context) (message.Message, error) {
		return p.once(ctx, factor)
	}, emit)
}
