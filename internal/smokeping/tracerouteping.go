package smokeping

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

const tracerouteOutputLimit = 1 << 20

type tracerouteOutput struct {
	buffer   bytes.Buffer
	overflow bool
}

func (b *tracerouteOutput) Write(p []byte) (int, error) {
	remaining := tracerouteOutputLimit - b.buffer.Len()
	if remaining <= 0 {
		b.overflow = true
		return len(p), nil
	}
	if len(p) > remaining {
		b.overflow = true
		_, _ = b.buffer.Write(p[:remaining])
		return len(p), nil
	}
	return b.buffer.Write(p)
}

func (b *tracerouteOutput) String() string { return b.buffer.String() }

// TraceroutePingProbe collects the RTT to one numeric IPv4 router along a
// traceroute toward a separate destination.
type TraceroutePingProbe struct {
	Name, Command, Host, DestHost string
	Count, MinTTL, MaxTTL         int
	Wait                          float64
	Interval                      time.Duration
}

func (p TraceroutePingProbe) validate() error {
	host, destination := net.ParseIP(p.Host), net.ParseIP(p.DestHost)
	if p.Name == "" || p.Command == "" || host == nil || host.To4() == nil ||
		destination == nil || destination.To4() == nil || p.Count < 1 || p.Count > 1000 ||
		p.MinTTL < 1 || p.MaxTTL < p.MinTTL || p.MaxTTL > 255 ||
		p.Wait <= 0 || p.Wait > 60 || math.IsNaN(p.Wait) || math.IsInf(p.Wait, 0) || p.Interval <= 0 {
		return errors.New("invalid SmokePing TraceroutePing probe")
	}
	return nil
}

func tracerouteMillis(value, unit string) (float64, bool) {
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	switch strings.ToLower(unit) {
	case "", "ms", "msec", "millisecond", "milliseconds":
	case "s", "sec", "second", "seconds":
		n *= 1000
	case "us", "usec", "microsecond", "microseconds":
		n /= 1000
	default:
		return 0, false
	}
	return n, !math.IsNaN(n) && !math.IsInf(n, 0)
}

// ParseTraceroutePingRTTs extracts matching router response times from
// numeric traceroute output, returning milliseconds.
func ParseTraceroutePingRTTs(output, host string) []float64 {
	want := net.ParseIP(host)
	if want == nil || want.To4() == nil {
		return nil
	}
	var values []float64
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 4 {
			continue
		}
		ttl, err := strconv.Atoi(fields[0])
		if err != nil || ttl < 1 || ttl > 255 {
			continue
		}
		address := net.ParseIP(fields[1])
		if address == nil || address.To4() == nil || !address.Equal(want) {
			continue
		}
		value, ok := tracerouteMillis(fields[2], fields[3])
		if ok {
			values = append(values, value)
		}
	}
	return values
}

func (p TraceroutePingProbe) traceTimeout() time.Duration {
	timeout := time.Duration(p.Wait*float64(time.Second)*float64(p.MaxTTL)) + 2*time.Second
	if timeout > 2*time.Minute {
		return 2 * time.Minute
	}
	if timeout < 2*time.Second {
		return 2 * time.Second
	}
	return timeout
}

func (p TraceroutePingProbe) args() []string {
	return []string{
		"-n", "-w", strconv.FormatFloat(p.Wait, 'f', -1, 64),
		"-f", strconv.Itoa(p.MinTTL), "-m", strconv.Itoa(p.MaxTTL),
		"-q", "1", p.DestHost,
	}
}

func (p TraceroutePingProbe) trace(ctx context.Context) ([]float64, error) {
	traceCtx, cancel := context.WithTimeout(ctx, p.traceTimeout())
	defer cancel()
	cmd := probe.NewCommand(traceCtx, p.Command, p.args()...)
	var stdout, stderr tracerouteOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := probe.RunCommand(traceCtx, cmd)
	if probe.HasCleanupError(err) {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if traceCtx.Err() != nil {
		return nil, fmt.Errorf("traceroute timed out after %s", p.traceTimeout())
	}
	if stdout.overflow || stderr.overflow {
		return nil, errors.New("TraceroutePing output exceeds 1 MiB per stream")
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return nil, fmt.Errorf("traceroute failed: %w", err)
		}
		logging.Printf("ashtray.smokeping.traceroute", "WARNING", "probe %q: traceroute failed: %v: %s", p.Name, err, strings.TrimSpace(stderr.String()))
	}
	values := ParseTraceroutePingRTTs(stdout.String(), p.Host)
	if len(values) > 1 {
		values = values[:1]
	}
	return values, nil
}

// Once performs one TraceroutePing measurement cycle.
func (p TraceroutePingProbe) Once(ctx context.Context) (message.Message, error) {
	if err := p.validate(); err != nil {
		return message.Message{}, err
	}
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	values := make([]float64, 0, p.Count)
	for i := 0; i < p.Count; i++ {
		samples, err := p.trace(ctx)
		if err != nil {
			return message.Message{}, err
		}
		values = append(values, samples...)
		if len(values) > p.Count {
			return message.Message{}, errors.New("TraceroutePing returned too many samples")
		}
	}
	sort.Float64s(values)
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

// Run repeatedly performs TraceroutePing measurement cycles.
func (p TraceroutePingProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	if err := p.validate(); err != nil {
		return err
	}
	return probe.RunTimed(ctx, p.Interval, p.Once, emit)
}
