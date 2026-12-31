package smokeping

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

// QstatOptions contains supported native Qstat probe settings.
type QstatOptions struct {
	Game, Port, Timeout, SourceAddress, SourcePort string
}

// QstatProbe measures game servers through quakestat.
type QstatProbe struct {
	Name, Command, Host string
	Count               int
	Interval            time.Duration
	Options             QstatOptions
}

var qstatPing = regexp.MustCompile(`^\s*<ping>(\d+)</ping>\s*$`)
var qstatGame = regexp.MustCompile(`^[A-Za-z0-9_]{1,32}$`)

func (o QstatOptions) validate() error {
	if !qstatGame.MatchString(o.Game) {
		return errors.New("invalid Qstat game")
	}
	for _, entry := range []struct {
		name, value string
		max         uint64
	}{{"port", o.Port, 65535}, {"timeout", o.Timeout, 300}} {
		if entry.value == "" {
			continue
		}
		n, err := strconv.ParseUint(entry.value, 10, 32)
		if err != nil || !digitsValue.MatchString(entry.value) || n > entry.max {
			return fmt.Errorf("invalid Qstat %s", entry.name)
		}
	}
	if o.SourceAddress != "" {
		ip := net.ParseIP(o.SourceAddress)
		if ip == nil || ip.To4() == nil || strings.Contains(o.SourceAddress, ":") {
			return errors.New("invalid Qstat sourceaddress")
		}
	}
	if o.SourcePort != "" {
		ports := strings.Split(o.SourcePort, "-")
		if len(ports) > 2 {
			return errors.New("invalid Qstat sourceport")
		}
		var previous uint64
		for i, port := range ports {
			n, err := strconv.ParseUint(port, 10, 16)
			if err != nil || !digitsValue.MatchString(port) || (i > 0 && n < previous) {
				return errors.New("invalid Qstat sourceport")
			}
			previous = n
		}
	}
	return nil
}

func (p QstatProbe) validate() error {
	if p.Name == "" || p.Command == "" || p.Host == "" || strings.HasPrefix(p.Host, "-") ||
		strings.ContainsAny(p.Host, " \t\r\n\x00/") || p.Count < 1 || p.Count > 1000 ||
		p.Interval <= 0 {
		return errors.New("invalid SmokePing Qstat probe")
	}
	return p.Options.validate()
}

// Once performs one Qstat measurement cycle.
func (p QstatProbe) Once(ctx context.Context) (message.Message, error) {
	if err := p.validate(); err != nil {
		return message.Message{}, err
	}
	opts := p.Options
	args := []string{"-nocfg", "-xml"}
	for _, entry := range [][2]string{{"-timeout", opts.Timeout}, {"-srcip", opts.SourceAddress}, {"-srcport", opts.SourcePort}} {
		if entry[1] != "" && entry[1] != "0" {
			args = append(args, entry[0], entry[1])
		}
	}
	host := p.Host
	if opts.Port != "" && opts.Port != "0" && !strings.Contains(host, ":") {
		host += ":" + opts.Port
	}
	args = append(args, "-"+opts.Game, host)
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	timeout := 5
	if opts.Timeout != "" {
		timeout, _ = strconv.Atoi(opts.Timeout)
	}
	cycle, cancel := context.WithTimeout(ctx, time.Duration(p.Count*timeout+1)*time.Second)
	defer cancel()
	values := make([]float64, 0, p.Count)
	for i := 0; i < p.Count; i++ {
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
			logging.Printf("ashtray.smokeping.qstat", "WARNING", "probe %q exceeded its cycle timeout", p.Name)
			return sampleMessage(p.Name, p.Host, p.Count, ts, nil)
		}
		if output.overflow || stderr.overflow {
			return message.Message{}, errors.New("qstat output exceeds 16 MiB")
		}
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				return message.Message{}, fmt.Errorf("qstat failed: %w", err)
			}
			logging.Printf("ashtray.smokeping.qstat", "WARNING", "probe %q: qstat exited: %v", p.Name, err)
		}
		var value float64
		found := false
		for _, line := range strings.Split(output.String(), "\n") {
			match := qstatPing.FindStringSubmatch(line)
			if match == nil {
				continue
			}
			value, err = strconv.ParseFloat(match[1], 64)
			if err != nil || math.IsInf(value, 0) {
				return message.Message{}, errors.New("invalid qstat ping")
			}
			found = true
		}
		if found {
			values = append(values, value)
		}
	}
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

// Run repeatedly measures and emits Qstat results.
func (p QstatProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	if err := p.validate(); err != nil {
		return err
	}
	return probe.RunTimed(ctx, p.Interval, p.Once, emit)
}
