// Package fping runs fping and translates its output to probe messages.
package fping

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/dynamicaddr"
	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

// Probe describes an fping probe.
type Probe struct {
	Name               string
	Command            string
	CommandArgs        []string
	Hosts              []string
	Count              int
	Period             int
	Interval           time.Duration
	ProcessTimeout     time.Duration
	SmokeMedian        bool
	SmokeMode          bool
	SmokeOptions       SmokeOptions
	DynamicAddressFile string
	DynamicTargetHost  string
}

// SmokeOptions holds the supported native SmokePing FPing settings.
type SmokeOptions struct {
	MinIntervalMillis  *int
	HostIntervalMillis *int
	TimeoutMillis      *int
	PacketSize         int
	Protocol           string
	SourceAddress      string
	Interface          string
	TOS                string
	FWMark             string
	BlazeMode          bool
	UseStdout          bool
}

// ParseLine parses a single fping count-mode result.
func ParseLine(line string) (map[string]any, error) {
	host, raw, ok := strings.Cut(line, " : ")
	host = strings.TrimSpace(host)
	if !ok || host == "" {
		return nil, fmt.Errorf("invalid fping result %q", line)
	}
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil, fmt.Errorf("empty fping result for %q", host)
	}
	values := make([]float64, 0, len(fields))
	var sum float64
	for _, field := range fields {
		if field == "-" {
			continue
		}
		n, err := strconv.ParseFloat(field, 64)
		if err != nil || n < 0 || !isFinite(n) {
			return nil, fmt.Errorf("invalid latency %q for %q", field, host)
		}
		values = append(values, n)
		sum += n
		if !isFinite(sum) {
			return nil, fmt.Errorf("latencies overflow for %q", host)
		}
	}
	row := map[string]any{
		"host": host,
		"cnt":  len(fields),
		"loss": float64(len(fields)-len(values)) / float64(len(fields)),
		"data": values,
	}
	if len(values) != 0 {
		minimum, maximum := values[0], values[0]
		for _, v := range values[1:] {
			if v < minimum {
				minimum = v
			}
			if v > maximum {
				maximum = v
			}
		}
		row["min"], row["max"] = minimum, maximum
		row["avg"], row["last"] = sum/float64(len(values)), values[len(values)-1]
	}
	return row, nil
}

func isFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func (p Probe) validate() error {
	if p.Name == "" || p.Command == "" || p.Count <= 0 || p.Period <= 0 || p.Interval <= 0 {
		return errors.New("fping requires a name, command, positive count, period and interval")
	}
	if p.ProcessTimeout < 0 {
		return errors.New("fping process timeout must not be negative")
	}
	if len(p.Hosts) == 0 {
		return errors.New("fping requires at least one host")
	}
	if p.SmokeMode && ((p.SmokeOptions.MinIntervalMillis != nil && *p.SmokeOptions.MinIntervalMillis < 0) ||
		(p.SmokeOptions.HostIntervalMillis != nil && *p.SmokeOptions.HostIntervalMillis < 0) ||
		(p.SmokeOptions.TimeoutMillis != nil && *p.SmokeOptions.TimeoutMillis < 0) ||
		(p.SmokeOptions.PacketSize != 0 && (p.SmokeOptions.PacketSize < 12 || p.SmokeOptions.PacketSize > 64000)) ||
		(p.SmokeOptions.Protocol != "" && p.SmokeOptions.Protocol != "4" && p.SmokeOptions.Protocol != "6")) {
		return errors.New("invalid SmokePing fping options")
	}
	for _, host := range p.Hosts {
		if p.DynamicAddressFile != "" && host == p.DynamicTargetHost {
			continue
		}
		if host == "" || strings.HasPrefix(host, "-") {
			return fmt.Errorf("invalid fping host %q", host)
		}
	}
	if p.DynamicAddressFile != "" && (p.DynamicTargetHost == "" || len(p.Hosts) != 1) {
		return errors.New("invalid dynamic SmokePing fping target")
	}
	return nil
}

// Once runs fping once. Exit status 1 is expected for unreachable hosts.
func (p Probe) Once(ctx context.Context) (message.Message, error) {
	dynamicTarget := ""
	var dynamicModTime int64
	if p.DynamicAddressFile != "" {
		if err := p.validate(); err != nil {
			return message.Message{}, err
		}
		dynamicTarget = p.DynamicTargetHost
		if dynamicTarget == "" {
			return message.Message{}, errors.New("dynamic SmokePing target is missing its configured host")
		}
		address, modTime, err := dynamicaddr.Read(p.DynamicAddressFile)
		if errors.Is(err, os.ErrNotExist) {
			return message.Message{Type: "fping", Source: p.Name, TS: float64(time.Now().UnixNano()) / float64(time.Second), Data: []map[string]any{}}, nil
		}
		if err != nil {
			return message.Message{}, fmt.Errorf("read SmokePing dynamic address: %w", err)
		}
		dynamicModTime = modTime
		p.Hosts = []string{address}
	}
	if err := p.validate(); err != nil {
		return message.Message{}, err
	}
	args := []string{"-u", fmt.Sprintf("-C%d", p.Count), fmt.Sprintf("-p%d", p.Period), "-e"}
	if p.SmokeMode {
		count := p.Count
		if p.SmokeOptions.BlazeMode {
			count++
		}
		args = []string{"-C", strconv.Itoa(count), "-q", "-B1", "-r1"}
		if p.SmokeOptions.Protocol != "" {
			args = append(args, "-"+p.SmokeOptions.Protocol)
		}
		if p.SmokeOptions.PacketSize != 0 {
			args = append(args, "-b"+strconv.Itoa(p.SmokeOptions.PacketSize))
		}
		if p.SmokeOptions.TimeoutMillis != nil {
			args = append(args, "-t"+strconv.Itoa(*p.SmokeOptions.TimeoutMillis))
		}
		minInterval := 10
		if p.SmokeOptions.MinIntervalMillis != nil {
			minInterval = *p.SmokeOptions.MinIntervalMillis
		}
		args = append(args, "-i"+strconv.Itoa(minInterval))
		if p.SmokeOptions.HostIntervalMillis != nil {
			args = append(args, "-p"+strconv.Itoa(*p.SmokeOptions.HostIntervalMillis))
		}
		if p.SmokeOptions.Interface != "" {
			args = append(args, "--iface="+p.SmokeOptions.Interface)
		}
		if p.SmokeOptions.SourceAddress != "" {
			args = append(args, "-S"+p.SmokeOptions.SourceAddress)
		}
		if p.SmokeOptions.TOS != "" && p.SmokeOptions.TOS != "0" {
			args = append(args, "-O"+p.SmokeOptions.TOS)
		}
		if p.SmokeOptions.FWMark != "" {
			args = append(args, "-k"+p.SmokeOptions.FWMark)
		}
	}
	seen := make(map[string]bool)
	for _, host := range p.Hosts {
		if !seen[host] {
			args = append(args, host)
			seen[host] = true
		}
	}
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	out, failureOutput, err := p.execute(ctx, append(append([]string(nil), p.CommandArgs...), args...))
	exitCode := 0
	if err != nil {
		var exit *exec.ExitError
		if probe.HasCleanupError(err) {
			return message.Message{}, err
		}
		if ctx.Err() != nil {
			return message.Message{}, ctx.Err()
		}
		if !errors.As(err, &exit) || (exit.ExitCode() != 1 && exit.ExitCode() != 2) {
			return message.Message{}, fmt.Errorf("fping failed: %w: %s", err, strings.TrimSpace(string(failureOutput)))
		}
		exitCode = exit.ExitCode()
	}
	msg := message.Message{Type: "fping", Source: p.Name, TS: ts, Data: []map[string]any{}}
	diagnostics := false
	diagnosedHosts := make(map[string]bool)
	reportedHosts := make(map[string]bool)
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		diagnostic := ""
		for host := range seen {
			if strings.HasPrefix(line, host+": ") && len(line) > len(host)+2 {
				diagnostic = host
				break
			}
		}
		if diagnostic != "" {
			diagnostics = true
			logging.Printf("ashtray.plugins.fping", "WARNING", "probe %q: fping: %s", p.Name, line)
			if p.SmokeMode {
				diagnosedHosts[diagnostic] = true
			} else {
				msg.Data = append(msg.Data, nil)
			}
			continue
		}
		if p.SmokeMode && !strings.Contains(line, " : ") {
			logging.Printf("ashtray.plugins.fping", "WARNING", "probe %q: fping: %s", p.Name, line)
			continue
		}
		if p.SmokeMode && p.SmokeOptions.BlazeMode {
			host, raw, ok := strings.Cut(line, " : ")
			fields := strings.Fields(raw)
			if !ok || len(fields) != p.Count+1 {
				return message.Message{}, fmt.Errorf("invalid blazemode fping result %q", line)
			}
			line = host + " : " + strings.Join(fields[1:], " ")
		}
		row, err := ParseLine(line)
		if err != nil {
			return message.Message{}, err
		}
		if p.SmokeMode && !seen[row["host"].(string)] {
			return message.Message{}, fmt.Errorf("fping returned an unexpected host %q", row["host"])
		}
		reportedHosts[row["host"].(string)] = true
		if p.SmokeMedian {
			values := row["data"].([]float64)
			if len(values) > 0 {
				sorted := append([]float64(nil), values...)
				sort.Float64s(sorted)
				row["median"] = sorted[len(sorted)/2]
			}
		}
		msg.Data = append(msg.Data, row)
	}
	if p.SmokeMode && exitCode == 2 {
		for _, line := range strings.Split(string(failureOutput), "\n") {
			for host := range seen {
				if strings.HasPrefix(line, host+": ") && len(line) > len(host)+2 && !diagnosedHosts[host] {
					logging.Printf("ashtray.plugins.fping", "WARNING", "probe %q: fping: %s", p.Name, line)
					diagnosedHosts[host], diagnostics = true, true
				}
			}
		}
	}
	if p.SmokeMode {
		for _, host := range p.Hosts {
			if diagnosedHosts[host] && !reportedHosts[host] {
				msg.Data = append(msg.Data, map[string]any{"host": host, "cnt": p.Count, "loss": float64(1), "data": []float64{}})
				reportedHosts[host] = true
			}
		}
	}
	if exitCode == 2 && !diagnostics {
		return message.Message{}, fmt.Errorf("fping failed: %w: %s", err, strings.TrimSpace(string(failureOutput)))
	}
	if len(msg.Data) == 0 {
		return message.Message{}, errors.New("fping returned no results")
	}
	if dynamicTarget != "" {
		for _, row := range msg.Data {
			if row != nil {
				row["host"] = dynamicTarget
				row[dynamicaddr.ModTimeField] = dynamicModTime
			}
		}
	}
	return msg, nil
}

// Run repeatedly probes and sends results until cancelled or an error occurs.
func (p Probe) Run(ctx context.Context, emit func(message.Message) error) error {
	if err := p.validate(); err != nil {
		return err
	}
	return probe.RunTimed(ctx, p.Interval, skipTimedOutProcess(p.Name, p.Once), emit)
}

func skipTimedOutProcess(name string, once func(context.Context) (message.Message, error)) func(context.Context) (message.Message, error) {
	return func(ctx context.Context) (message.Message, error) {
		msg, err := once(ctx)
		if ctx.Err() == nil && errors.Is(err, errProcessTimeout) {
			logging.Printf("ashtray.plugins.fping", "WARNING", "probe %q: %v; skipping cycle", name, err)
			return message.Message{}, probe.ErrSkipCycle
		}
		return msg, err
	}
}
