package smokeping

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

// DNSProbe runs the SmokePing DNS probe through dig.
type DNSProbe struct {
	Name, Command, Host, Lookup, Server            string
	Transport, Endpoint, TLSServerName, RecordType string
	Port                                           int
	Count                                          int
	Interval                                       time.Duration
	Timeout                                        time.Duration
	RequireNoError                                 bool
	RequireAnswers                                 int
}

var digQueryTime = regexp.MustCompile(`(?i)query time:\s+([0-9.]+)\s+msec`)
var digStatus = regexp.MustCompile(`(?m)^;;[ \t]*->>HEADER<<- opcode: [A-Z]+, status: ([A-Z0-9]{1,32}),`)
var digAnswerCount = regexp.MustCompile(`(?m)^;;[ \t]*flags:[^\r\n]*\bANSWER:[ \t]*([0-9]{1,5})(?:,|[ \t]*$)`)

const (
	digAttemptTimeout = 20 * time.Second
	minDNSTimeout     = time.Millisecond
	maxDNSTimeout     = 300 * time.Second
)

func parseDNSTimeout(value string) (time.Duration, error) {
	seconds, err := strconv.ParseFloat(value, 64)
	if err != nil || !secondsValue.MatchString(value) || math.IsInf(seconds, 0) ||
		seconds < 0.001 || seconds > 300 {
		return 0, errors.New("DNS timeout must be between 0.001 and 300 seconds")
	}
	return time.Duration(seconds * float64(time.Second)), nil
}

func (p DNSProbe) validate() error {
	if p.Name == "" || p.Host == "" || p.Lookup == "" ||
		p.Count < 1 || p.Count > 1000 || p.Interval <= 0 || p.RequireAnswers < 0 || p.RequireAnswers > 65535 ||
		(p.Timeout != 0 && (p.Timeout < minDNSTimeout || p.Timeout > maxDNSTimeout)) ||
		strings.ContainsAny(p.Host+p.Lookup+p.Server, " \t\r\n/") ||
		strings.ContainsAny(p.Lookup[:1], "-+@") ||
		(p.Server != "" && strings.ContainsAny(p.Server[:1], "-+@")) {
		return errors.New("invalid SmokePing DNS probe")
	}
	if p.Transport == "" {
		if p.Command == "" || p.Server == "" || p.Endpoint != "" || p.RecordType != "" || p.Port != 0 {
			return errors.New("invalid SmokePing DNS probe")
		}
	} else if err := validateEncryptedDNSOptions(p.Transport, p.Server, p.Endpoint, p.TLSServerName, p.RecordType, p.Port); err != nil {
		return fmt.Errorf("invalid SmokePing DNS probe: %w", err)
	}
	return nil
}

// Once performs one DNS measurement cycle.
func (p DNSProbe) Once(ctx context.Context) (message.Message, error) {
	timeout := p.Timeout
	if timeout == 0 {
		timeout = digAttemptTimeout
	}
	if p.Transport != "" {
		return p.onceEncrypted(ctx, timeout)
	}
	return p.once(ctx, timeout)
}

func (p DNSProbe) once(ctx context.Context, timeout time.Duration) (message.Message, error) {
	if err := p.validate(); err != nil {
		return message.Message{}, err
	}
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	values := make([]float64, 0, p.Count)
	for i := 0; i < p.Count; i++ {
		attempt, cancel := context.WithTimeout(ctx, timeout)
		stdout, stderr, err := runBoundedProbe(attempt, p.Command, []string{"@" + p.Server, p.Lookup})
		timedOut := errors.Is(attempt.Err(), context.DeadlineExceeded)
		cancel()
		if probe.HasCleanupError(err) {
			return message.Message{}, err
		}
		if ctx.Err() != nil {
			return message.Message{}, ctx.Err()
		}
		if timedOut {
			logging.Printf("ashtray.smokeping.dns", "WARNING", "probe %q: dig attempt %d timed out after %s", p.Name, i+1, timeout)
			continue
		}
		if stdout.overflow || stderr.overflow {
			logging.Printf("ashtray.smokeping.dns", "WARNING", "probe %q: dig attempt %d output exceeds 16 MiB per stream", p.Name, i+1)
			continue
		}
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) && !errors.Is(err, errProbePipeDrain) {
				return message.Message{}, fmt.Errorf("dig failed: %w", err)
			}
			detail := strings.TrimSpace(stderr.String())
			if len(detail) > 4096 {
				detail = detail[:4096] + "..."
			}
			logging.Printf("ashtray.smokeping.dns", "WARNING", "probe %q: dig attempt %d failed: %v: %s", p.Name, i+1, err, detail)
			if errors.Is(err, errProbePipeDrain) || p.RequireNoError || p.RequireAnswers > 0 {
				continue
			}
		}
		if p.RequireNoError {
			status := digStatus.FindSubmatch(stdout.Bytes())
			if len(status) < 2 || string(status[1]) != "NOERROR" {
				if len(status) < 2 {
					logging.Printf("ashtray.smokeping.dns", "WARNING", "probe %q: dig attempt %d returned no DNS status", p.Name, i+1)
				} else {
					logging.Printf("ashtray.smokeping.dns", "WARNING", "probe %q: dig attempt %d returned DNS status %s", p.Name, i+1, status[1])
				}
				continue
			}
		}
		if p.RequireAnswers > 0 {
			match := digAnswerCount.FindSubmatch(stdout.Bytes())
			if len(match) < 2 {
				logging.Printf("ashtray.smokeping.dns", "WARNING", "probe %q: dig attempt %d returned no DNS answer count", p.Name, i+1)
				continue
			}
			answers, err := strconv.Atoi(string(match[1]))
			if err != nil || answers > 65535 || answers < p.RequireAnswers {
				logging.Printf("ashtray.smokeping.dns", "WARNING", "probe %q: dig attempt %d did not meet the minimum answer count", p.Name, i+1)
				continue
			}
		}
		match := digQueryTime.FindSubmatch(stdout.Bytes())
		if match == nil {
			logging.Printf("ashtray.smokeping.dns", "WARNING", "probe %q: dig attempt %d returned no query time", p.Name, i+1)
			continue
		}
		value, err := strconv.ParseFloat(string(match[1]), 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			valueText := string(match[1])
			if len(valueText) > 128 {
				valueText = valueText[:128] + "..."
			}
			return message.Message{}, fmt.Errorf("invalid dig query time %q", valueText)
		}
		values = append(values, value)
	}
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

// Run repeatedly measures and emits DNS results.
func (p DNSProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	if err := p.validate(); err != nil {
		return err
	}
	return probe.RunTimed(ctx, p.Interval, p.Once, emit)
}
