// Package command runs a configured command for each host and reads YAML output.
package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

type Probe struct {
	Name     string
	Command  string
	Hosts    []string
	Interval time.Duration
}

// arguments implements the quoted-word subset of Python shlex.split.
func arguments(command, host string) ([]string, error) {
	var formatted strings.Builder
	for i := 0; i < len(command); {
		switch {
		case strings.HasPrefix(command[i:], "{host}"):
			formatted.WriteString(host)
			i += len("{host}")
		case strings.HasPrefix(command[i:], "{{"):
			formatted.WriteByte('{')
			i += 2
		case strings.HasPrefix(command[i:], "}}"):
			formatted.WriteByte('}')
			i += 2
		case command[i] == '{' || command[i] == '}':
			return nil, errors.New("unsupported command format expression")
		default:
			formatted.WriteByte(command[i])
			i++
		}
	}
	var args []string
	var word strings.Builder
	var quote rune
	started, escaped := false, false
	for _, c := range formatted.String() {
		if escaped {
			if quote == '"' && c != '"' && c != '\\' {
				word.WriteByte('\\')
			}
			word.WriteRune(c)
			escaped = false
			started = true
			continue
		}
		if c == '\\' && quote != '\'' {
			escaped = true
			started = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				word.WriteRune(c)
			}
			started = true
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			started = true
		} else if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			if started {
				args = append(args, word.String())
				word.Reset()
				started = false
			}
		} else {
			word.WriteRune(c)
			started = true
		}
	}
	if quote != 0 || escaped {
		return nil, errors.New("unterminated quote or escape in command")
	}
	if started {
		args = append(args, word.String())
	}
	if len(args) == 0 || args[0] == "" {
		return nil, errors.New("command must contain an executable")
	}
	return args, nil
}

func (p Probe) Validate() error {
	if p.Name == "" || p.Command == "" || p.Interval <= 0 || len(p.Hosts) == 0 {
		return errors.New("command probe requires a name, command, hosts and positive interval")
	}
	for _, host := range p.Hosts {
		if host == "" {
			return errors.New("command probe host cannot be empty")
		}
		if _, err := arguments(p.Command, host); err != nil {
			return err
		}
	}
	return nil
}

// CheckExecutables checks the executable selected for each host.
func (p Probe) CheckExecutables() error {
	if err := p.Validate(); err != nil {
		return err
	}
	for _, host := range p.Hosts {
		args, err := arguments(p.Command, host)
		if err != nil {
			return err
		}
		if _, err := exec.LookPath(args[0]); err != nil {
			return fmt.Errorf("command for %q: %w", host, err)
		}
	}
	return nil
}

func (p Probe) Once(ctx context.Context) (message.Message, error) {
	if err := p.Validate(); err != nil {
		return message.Message{}, err
	}
	msg := message.Message{Type: "command", Source: p.Name, TS: float64(time.Now().UnixNano()) / float64(time.Second), Data: make([]map[string]any, 0, len(p.Hosts))}
	for _, host := range p.Hosts {
		args, err := arguments(p.Command, host)
		if err != nil {
			return message.Message{}, err
		}
		out, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput()
		if err != nil {
			if ctx.Err() != nil {
				return message.Message{}, ctx.Err()
			}
			return message.Message{}, fmt.Errorf("command for %q failed: %w: %s", host, err, strings.TrimSpace(string(out)))
		}
		decoder := yaml.NewDecoder(strings.NewReader(string(out)))
		var row map[string]any
		if err := decoder.Decode(&row); err != nil || row == nil {
			return message.Message{}, fmt.Errorf("command for %q must return a YAML mapping: %v", host, err)
		}
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			return message.Message{}, fmt.Errorf("command for %q must return one YAML document", host)
		}
		if _, err := json.Marshal(row); err != nil {
			return message.Message{}, fmt.Errorf("command for %q returned non-JSON data: %w", host, err)
		}
		msg.Data = append(msg.Data, row)
	}
	return msg, nil
}

func (p Probe) Run(ctx context.Context, emit func(message.Message) error) error {
	if err := p.Validate(); err != nil {
		return err
	}
	return probe.RunTimed(ctx, p.Interval, p.Once, emit)
}
