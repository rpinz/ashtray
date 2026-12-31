package smokeping

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

// AnotherSSHOptions contains the supported inherited AnotherSSH settings.
type AnotherSSHOptions struct {
	Greeting, Interval   string
	Port                 int
	Timeout, MinInterval time.Duration
}

func parseAnotherSSHOptions(values map[string]string) (AnotherSSHOptions, error) {
	options := AnotherSSHOptions{Greeting: "SSH-Latency-Measurement-Sorry-for-this-logmessage", Interval: "established", Port: 22, Timeout: 5 * time.Second, MinInterval: 500 * time.Millisecond}
	if value, ok := values["greeting"]; ok {
		if len(value) > 1024 || strings.ContainsAny(value, "\x00\r\n") {
			return AnotherSSHOptions{}, errors.New("invalid AnotherSSH greeting")
		}
		options.Greeting = value
	}
	if value, ok := values["interval"]; ok {
		if value != "connect" && value != "established" && value != "complete" {
			return AnotherSSHOptions{}, errors.New("invalid AnotherSSH interval")
		}
		options.Interval = value
	}
	timeout, minimum, err := parseAnotherNetworkTiming(values)
	if err != nil {
		return AnotherSSHOptions{}, fmt.Errorf("AnotherSSH: %w", err)
	}
	options.Timeout, options.MinInterval = timeout, minimum
	return options, nil
}

func parseAnotherNetworkTiming(values map[string]string) (time.Duration, time.Duration, error) {
	timeout, minimum := 5*time.Second, 500*time.Millisecond
	if value, ok := values["timeout"]; ok {
		n, err := strconv.Atoi(value)
		if err != nil || !digitsValue.MatchString(value) || n < 1 || n > 300 {
			return 0, 0, errors.New("timeout must be 1-300 seconds")
		}
		timeout = time.Duration(n) * time.Second
	}
	if value, ok := values["mininterval"]; ok {
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || !secondsValue.MatchString(value) || math.IsInf(n, 0) || n > 300 {
			return 0, 0, errors.New("invalid mininterval")
		}
		minimum = time.Duration(n * float64(time.Second))
	}
	return timeout, minimum, nil
}

// AnotherSSHProbe measures an SSH greeting and intentional protocol mismatch.
type AnotherSSHProbe struct {
	Name, Host string
	Count      int
	Interval   time.Duration
	Options    AnotherSSHOptions
}

// Once performs one AnotherSSH measurement cycle.
func (p AnotherSSHProbe) Once(ctx context.Context) (message.Message, error) {
	opts := p.Options
	if p.Name == "" || p.Host == "" || p.Count < 1 || p.Count > 1000 || p.Interval <= 0 ||
		opts.Port < 1 || opts.Port > 65535 || opts.Timeout <= 0 || opts.MinInterval < 0 ||
		opts.Greeting == "" || len(opts.Greeting) > 1024 || strings.ContainsAny(opts.Greeting, "\x00\r\n") ||
		(opts.Interval != "connect" && opts.Interval != "established" && opts.Interval != "complete") {
		return message.Message{}, errors.New("invalid SmokePing AnotherSSH probe")
	}
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	values := make([]float64, 0, p.Count)
	var previous time.Time
	for i := 0; i < p.Count; i++ {
		if !previous.IsZero() {
			if delay := time.Until(previous.Add(opts.MinInterval)); delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return message.Message{}, ctx.Err()
				case <-timer.C:
				}
			}
		}
		previous = time.Now()
		value, err := p.measure(ctx, previous)
		if ctx.Err() != nil {
			return message.Message{}, ctx.Err()
		}
		if err != nil {
			logging.Printf("ashtray.smokeping.anotherssh", "WARNING", "probe %q: SSH measurement failed: %v", p.Name, err)
			continue
		}
		values = append(values, value)
	}
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

func (p AnotherSSHProbe) measure(ctx context.Context, start time.Time) (float64, error) {
	opts := p.Options
	conn, err := (&net.Dialer{Timeout: opts.Timeout}).DialContext(ctx, "tcp4", net.JoinHostPort(p.Host, strconv.Itoa(opts.Port)))
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	if err := conn.SetDeadline(time.Now().Add(opts.Timeout)); err != nil {
		return 0, err
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	buf := make([]byte, 1500)
	n, err := conn.Read(buf)
	bannerTime := time.Now()
	if err != nil || !strings.HasPrefix(string(buf[:n]), "SSH") {
		return 0, errors.New("no SSH greeting received")
	}
	if err := conn.SetDeadline(time.Now().Add(opts.Timeout)); err != nil {
		return 0, err
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	writeTime := time.Now()
	if _, err := conn.Write([]byte(opts.Greeting + "\n")); err != nil {
		return 0, err
	}
	if err := conn.SetReadDeadline(time.Now().Add(opts.Timeout)); err != nil {
		return 0, err
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	_, err = conn.Read(buf)
	end := time.Now()
	if err != nil {
		if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
			return 0, err
		}
		// The Perl probe only waits for readability, including EOF or a reset.
	}
	switch opts.Interval {
	case "connect":
		return float64(bannerTime.Sub(start)) / float64(time.Millisecond), nil
	case "established":
		return float64(end.Sub(writeTime)) / float64(time.Millisecond), nil
	default:
		return float64(end.Sub(start)) / float64(time.Millisecond), nil
	}
}

// Run repeatedly measures and emits AnotherSSH results.
func (p AnotherSSHProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	return probe.RunTimed(ctx, p.Interval, p.Once, emit)
}
