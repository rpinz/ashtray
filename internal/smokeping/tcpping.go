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

// TCPPingProbe invokes the SmokePing TCPPing probe executable.
type TCPPingProbe struct {
	Name, Command, Host string
	Count, Port         int
	Interval            time.Duration
}

var tcpCalibration = regexp.MustCompile(`bytes, ([0-9.]+)\sms\s+[^\n]*\n[^\n]*\n[^\n]*:\s+([0-9.]+)`)
var tcpResultLine = regexp.MustCompile(`^\S+\s+:\s+[\d.]`)

func (p TCPPingProbe) validate() error {
	if p.Name == "" || p.Command == "" || p.Host == "" || strings.HasPrefix(p.Host, "-") ||
		strings.ContainsAny(p.Host, " \t\r\n/") || p.Count < 1 || p.Count > 1000 ||
		p.Port < 0 || p.Port > 65535 || p.Interval <= 0 {
		return errors.New("invalid SmokePing TCPPing probe")
	}
	return nil
}

func (p TCPPingProbe) calibration(ctx context.Context) (float64, error) {
	cmd := probe.NewCommand(ctx, p.Command, "-C", "-x", "1", "localhost")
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
		return 0, errors.New("TCPPing calibration output exceeds 16 MiB")
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return 0, fmt.Errorf("TCPPing calibration: %w", err)
		}
	}
	match := tcpCalibration.FindStringSubmatch(output.String())
	if match == nil {
		logging.Printf("ashtray.smokeping.tcpping", "WARNING", "probe %q: assuming TCPPing reports milliseconds", p.Name)
		return 1000, nil
	}
	first, err1 := strconv.ParseFloat(match[1], 64)
	second, err2 := strconv.ParseFloat(match[2], 64)
	if err1 == nil && first == 0 {
		logging.Printf("ashtray.smokeping.tcpping", "WARNING", "probe %q: assuming TCPPing reports milliseconds", p.Name)
		return 1000, nil
	}
	factor := 1000 * second / first
	if err1 != nil || err2 != nil || first <= 0 || factor <= 0 || math.IsInf(factor, 0) || math.IsNaN(factor) {
		return 0, errors.New("invalid TCPPing calibration")
	}
	return factor, nil
}

// Once performs calibration and one TCPPing measurement.
func (p TCPPingProbe) Once(ctx context.Context) (message.Message, error) {
	if err := p.validate(); err != nil {
		return message.Message{}, err
	}
	factor, err := p.calibration(ctx)
	if err != nil {
		return message.Message{}, err
	}
	return p.once(ctx, factor)
}

func (p TCPPingProbe) once(ctx context.Context, factor float64) (message.Message, error) {
	args := []string{"-C", "-x", strconv.Itoa(p.Count), p.Host}
	if p.Port != 0 {
		args = append(args, strconv.Itoa(p.Port))
	}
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
		return message.Message{}, errors.New("TCPPing output exceeds 16 MiB")
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return message.Message{}, fmt.Errorf("TCPPing failed: %w", err)
		}
		logging.Printf("ashtray.smokeping.tcpping", "WARNING", "probe %q: TCPPing failed: %v: %s", p.Name, err, strings.TrimSpace(stderr.String()))
	}
	var values []float64
	for _, line := range strings.Split(stdout.String(), "\n") {
		if !tcpResultLine.MatchString(line) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 || fields[1] != ":" {
			continue
		}
		values = make([]float64, 0, len(fields)-2)
		for _, field := range fields[2:] {
			if len(field) == 0 || field[0] < '0' || field[0] > '9' {
				continue
			}
			n, err := strconv.ParseFloat(field, 64)
			millis := n / factor * 1000
			if err != nil || n < 0 || math.IsNaN(millis) || math.IsInf(millis, 0) {
				return message.Message{}, fmt.Errorf("invalid TCPPing sample %q", field)
			}
			values = append(values, millis)
		}
	}
	if len(values) > p.Count {
		return message.Message{}, errors.New("TCPPing returned too many samples")
	}
	if values == nil {
		values = []float64{}
	}
	sort.Float64s(values)
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

// Run calibrates once, then repeatedly measures and emits TCPPing results.
func (p TCPPingProbe) Run(ctx context.Context, emit func(message.Message) error) error {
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
