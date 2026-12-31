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

// SipSakOptions is the bounded subset of native target options.
type SipSakOptions struct {
	User       string
	Port       int
	KeepSecond bool
	Timeout    time.Duration
}

type SipSakProbe struct {
	Name, Command, Host string
	Count               int
	Interval            time.Duration
	Options             SipSakOptions
}

var sipHost = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$`)
var sipUser = regexp.MustCompile(`^[A-Za-z0-9_.!~*'()+-]{1,128}$`)
var sipReply = regexp.MustCompile(`\*\*\sreply`)
var sipTime = regexp.MustCompile(`(?:\sand|\sreceived\safter)\s(\d+(?:\.\d+)?)\sms\s`)

func parseSipSakOptions(values map[string]string, host string) (SipSakOptions, error) {
	opts := SipSakOptions{Timeout: 2 * time.Second, User: values["user"]}
	if v, ok := values["keep_second"]; ok {
		if v != "yes" && v != "no" {
			return opts, errors.New("invalid SipSak keep_second")
		}
		opts.KeepSecond = v == "yes"
	}
	if v, ok := values["sipsak_timeout"]; ok {
		seconds, err := strconv.ParseFloat(v, 64)
		if err != nil || !secondsValue.MatchString(v) || math.IsInf(seconds, 0) || seconds < 0.001 || seconds > 300 {
			return opts, errors.New("SipSak sipsak_timeout must be between 0.001 and 300 seconds")
		}
		opts.Timeout = time.Duration(seconds * float64(time.Second))
	}
	if err := opts.validate(host); err != nil {
		return opts, err
	}
	return opts, nil
}

func (o SipSakOptions) validate(host string) error {
	if !sipHost.MatchString(host) || (o.User != "" && !sipUser.MatchString(o.User)) ||
		o.Port < 0 || o.Port > 65535 || o.Timeout < time.Millisecond || o.Timeout > 300*time.Second {
		return errors.New("invalid SipSak host or options")
	}
	return nil
}

func (p SipSakProbe) validate() error {
	if p.Name == "" || p.Command == "" || p.Count < 1 || p.Count > 1000 || p.Interval <= 0 {
		return errors.New("invalid SmokePing SipSak probe")
	}
	return p.Options.validate(p.Host)
}

// Once performs one bounded SipSak run. Samples are returned in milliseconds.
func (p SipSakProbe) Once(ctx context.Context) (message.Message, error) {
	if err := p.validate(); err != nil {
		return message.Message{}, err
	}
	uri := p.Host
	if p.Options.User != "" && p.Options.User != "0" {
		uri = p.Options.User + "@" + uri
	}
	if p.Options.Port != 0 {
		uri += ":" + strconv.Itoa(p.Options.Port)
	}
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	cycle, cancel := context.WithTimeout(ctx, p.Options.Timeout)
	defer cancel()
	cmd := probe.NewCommand(cycle, p.Command, "-vv", "-A", strconv.Itoa(p.Count), "-s", "sip:"+uri)
	cmd.WaitDelay = time.Second
	var stdout, stderr boundedOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := probe.RunCommand(cycle, cmd)
	if probe.HasCleanupError(err) {
		return message.Message{}, err
	}
	if ctx.Err() != nil {
		return message.Message{}, ctx.Err()
	}
	if stdout.overflow || stderr.overflow {
		return message.Message{}, errors.New("SipSak output exceeds 16 MiB")
	}
	if cycle.Err() != nil {
		logging.Printf("ashtray.smokeping.sipsak", "WARNING", "probe %q: SipSak timed out after %s", p.Name, p.Options.Timeout)
	} else if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return message.Message{}, fmt.Errorf("SipSak failed: %w", err)
		}
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > 4096 {
			detail = detail[:4096] + "..."
		}
		logging.Printf("ashtray.smokeping.sipsak", "WARNING", "probe %q: SipSak failed: %v: %s", p.Name, err, detail)
	}
	parts := sipReply.Split(stdout.String(), -1)
	parts = parts[1:]
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	filter := ""
	if len(parts) > p.Count {
		filter = "provisional received"
		if p.Options.KeepSecond {
			filter = "final received"
		}
	}
	values := make([]float64, 0, p.Count)
	for _, part := range parts {
		if filter != "" && !strings.Contains(part, filter) {
			continue
		}
		match := sipTime.FindStringSubmatch(part)
		if match == nil {
			logging.Printf("ashtray.smokeping.sipsak", "WARNING", "probe %q: reply has no timing", p.Name)
			continue
		}
		value, err := strconv.ParseFloat(match[1], 64)
		if err != nil || math.IsInf(value, 0) {
			return message.Message{}, errors.New("invalid SipSak timing")
		}
		values = append(values, value)
	}
	if filter != "" && len(values) == 0 {
		logging.Printf("ashtray.smokeping.sipsak", "WARNING", "probe %q: no timed %s replies", p.Name, filter)
	}
	if len(values) > p.Count {
		return message.Message{}, errors.New("SipSak returned too many samples")
	}
	sort.Float64s(values)
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

func (p SipSakProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	if err := p.validate(); err != nil {
		return err
	}
	return probe.RunTimed(ctx, p.Interval, p.Once, emit)
}
