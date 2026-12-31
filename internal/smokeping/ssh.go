package smokeping

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

// SSHOptions contains the supported inherited ssh-keyscan settings.
type SSHOptions struct {
	KeyType, AddressFamily string
	Port                   int
}

func parseSSHOptions(values map[string]string) (SSHOptions, error) {
	options := SSHOptions{KeyType: "rsa", AddressFamily: "0", Port: 22}
	if value, ok := values["keytype"]; ok {
		options.KeyType = value
	}
	if options.KeyType != "rsa" && options.KeyType != "ecdsa" && options.KeyType != "ed25519" {
		return SSHOptions{}, errors.New("invalid SSH keytype")
	}
	if value, ok := values["ssh_af"]; ok {
		options.AddressFamily = value
	}
	if options.AddressFamily != "0" && options.AddressFamily != "4" && options.AddressFamily != "6" {
		return SSHOptions{}, errors.New("invalid SSH address family")
	}
	return options, nil
}

// SSHProbe measures the time until ssh-keyscan reports a server banner.
type SSHProbe struct {
	Name, Command, Host, InitHost string
	Count                         int
	Interval                      time.Duration
	Options                       SSHOptions
}

var keyscanBanner = regexp.MustCompile(`(?i)^# \S+ SSH-`)

func validSSHInitHost(host string) bool {
	return len(host) > 0 && len(host) <= 253 && remoteArgument.MatchString(host) &&
		!strings.HasPrefix(host, "-") && !strings.Contains(host, "/")
}

// CheckInitHost verifies the sender-local initialization host when configured.
func (p SSHProbe) CheckInitHost(ctx context.Context) error {
	if p.InitHost == "" {
		return nil
	}
	if p.Command == "" || !validSSHInitHost(p.InitHost) {
		return errors.New("invalid SSH initialization host")
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	cmd := probe.NewCommand(timeoutCtx, p.Command, "-t", "rsa,ecdsa,ed25519", p.InitHost)
	cmd.WaitDelay = time.Second
	result := &keyscanResult{start: time.Now()}
	stdout, stderr := &keyscanStream{result: result}, &keyscanStream{result: result}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := probe.RunCommand(timeoutCtx, cmd)
	stdout.observe(stdout.line)
	stderr.observe(stderr.line)
	if probe.HasCleanupError(err) {
		return err
	}
	if timeoutCtx.Err() != nil {
		return fmt.Errorf("SSH initialization: %w", timeoutCtx.Err())
	}
	if result.overflow {
		return errors.New("SSH initialization output exceeds 16 MiB")
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return fmt.Errorf("SSH initialization failed: %w", err)
		}
	}
	if !result.matched {
		return errors.New("SSH initialization output does not contain an SSH banner")
	}
	return nil
}

type keyscanResult struct {
	mu       sync.Mutex
	start    time.Time
	elapsed  time.Duration
	matched  bool
	overflow bool
}

type keyscanStream struct {
	result *keyscanResult
	line   string
	size   int
}

func (s *keyscanStream) Write(data []byte) (int, error) {
	s.size += len(data)
	if s.size > 16<<20 {
		s.result.mu.Lock()
		s.result.overflow = true
		s.result.mu.Unlock()
		return 0, errors.New("ssh-keyscan output exceeds 16 MiB")
	}
	s.line += string(data)
	for {
		line, rest, ok := strings.Cut(s.line, "\n")
		if !ok {
			break
		}
		s.line = rest
		s.observe(line)
	}
	return len(data), nil
}

func (s *keyscanStream) observe(line string) {
	if keyscanBanner.MatchString(line) {
		s.result.mu.Lock()
		if !s.result.matched {
			s.result.elapsed = time.Since(s.result.start)
			s.result.matched = true
		}
		s.result.mu.Unlock()
	}
}

// Once performs one ssh-keyscan measurement cycle.
func (p SSHProbe) Once(ctx context.Context) (message.Message, error) {
	o := p.Options
	if p.Name == "" || p.Command == "" || p.Host == "" || strings.HasPrefix(p.Host, "-") ||
		strings.ContainsAny(p.Host, " \t\r\n\x00") || p.Count < 1 || p.Count > 1000 || p.Interval <= 0 ||
		o.Port < 1 || o.Port > 65535 || (o.KeyType != "rsa" && o.KeyType != "ecdsa" && o.KeyType != "ed25519") ||
		(o.AddressFamily != "0" && o.AddressFamily != "4" && o.AddressFamily != "6") {
		return message.Message{}, errors.New("invalid SmokePing SSH probe")
	}
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	values := make([]float64, 0, p.Count)
	for i := 0; i < p.Count; i++ {
		args := []string{"-t", o.KeyType, "-p", strconv.Itoa(o.Port)}
		if o.AddressFamily != "0" {
			args = append(args, "-"+o.AddressFamily)
		}
		args = append(args, p.Host)
		timeoutCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		cmd := probe.NewCommand(timeoutCtx, p.Command, args...)
		cmd.WaitDelay = time.Second
		result := &keyscanResult{start: time.Now()}
		stdout, stderr := &keyscanStream{result: result}, &keyscanStream{result: result}
		cmd.Stdout, cmd.Stderr = stdout, stderr
		err := probe.RunCommand(timeoutCtx, cmd)
		stdout.observe(stdout.line)
		stderr.observe(stderr.line)
		timedOut := timeoutCtx.Err() != nil
		cancel()
		if probe.HasCleanupError(err) {
			return message.Message{}, err
		}
		if ctx.Err() != nil {
			return message.Message{}, ctx.Err()
		}
		if result.overflow {
			return message.Message{}, errors.New("ssh-keyscan output exceeds 16 MiB")
		}
		if err != nil {
			var exit *exec.ExitError
			if !timedOut && !errors.As(err, &exit) {
				return message.Message{}, fmt.Errorf("ssh-keyscan failed: %w", err)
			}
			logging.Printf("ashtray.smokeping.ssh", "WARNING", "probe %q: ssh-keyscan failed: %v", p.Name, err)
		}
		if result.matched {
			values = append(values, float64(result.elapsed)/float64(time.Millisecond))
		}
	}
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

// Run repeatedly measures and emits SSH results.
func (p SSHProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	return probe.RunTimed(ctx, p.Interval, p.Once, emit)
}
