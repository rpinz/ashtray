package fping

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

// MTRProbe runs traceroute and probes its discovered hops with fping.
type MTRProbe struct {
	Probe
	Target            string
	Traceroute        string
	TracerouteTimeout time.Duration
}

// ParseTraceroute extracts unique hops from numeric traceroute output.
func ParseTraceroute(output string) ([]string, error) {
	lines := strings.Split(output, "\n")
	var hosts []string
	seen := make(map[string]bool)
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) < 2 || strings.Trim(fields[1], "*") == "" {
			continue
		}
		host := fields[1]
		if !seen[host] {
			hosts = append(hosts, host)
			seen[host] = true
		}
	}
	if len(hosts) == 0 {
		return nil, errors.New("no traceroute path found")
	}
	return hosts, nil
}

// Once runs traceroute followed by fping and produces an fping_mtr message.
func (p MTRProbe) Once(ctx context.Context) (message.Message, error) {
	if p.Target == "" || strings.HasPrefix(p.Target, "-") || p.Traceroute == "" {
		return message.Message{}, errors.New("fping_mtr requires a target and traceroute command")
	}
	if p.TracerouteTimeout < 0 {
		return message.Message{}, errors.New("traceroute timeout must not be negative")
	}
	out, _, err := executeProcess(ctx, "traceroute", p.Traceroute, p.TracerouteTimeout, false, []string{"-n", "-w1", "-q1", p.Target})
	if err != nil {
		if probe.HasCleanupError(err) {
			return message.Message{}, err
		}
		if ctx.Err() != nil {
			return message.Message{}, ctx.Err()
		}
		return message.Message{}, fmt.Errorf("traceroute failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	hosts, err := ParseTraceroute(string(out))
	if err != nil {
		return message.Message{}, err
	}
	p.Probe.Hosts = hosts
	msg, err := p.Probe.Once(ctx)
	if err != nil {
		return message.Message{}, err
	}
	hops := make(map[string]any)
	allowed := make(map[string]bool, len(hosts))
	for _, host := range hosts {
		allowed[host] = true
	}
	for _, row := range msg.Data {
		host, _ := row["host"].(string)
		if allowed[host] {
			hops[host] = row
		}
	}
	msg.Type = "fping_mtr"
	msg.Data = []map[string]any{{"host": p.Target, "hops": hosts, "data": hops}}
	return msg, nil
}

// Run repeats traceroute and fping at the configured interval.
func (p MTRProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	return probe.RunTimed(ctx, p.Interval, skipTimedOutProcess(p.Name, p.Once), emit)
}
