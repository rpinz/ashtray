// Package rrd writes time-series data using the rrdtool command.
package rrd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/timeseries"
)

// Config contains the RRD database settings.
type Config struct {
	BaseDir     string
	Command     string
	Filename    string
	Field       string
	Step        int
	DataSources []string
	Archives    []string
}

// Get reads an AVERAGE series from an existing single-data-source RRD.
func (o *Output) Get(ctx context.Context, filename string, from, until int64) (timeseries.Series, error) {
	if from >= until {
		return timeseries.Series{}, errors.New("invalid RRD time range")
	}
	if !filepath.IsAbs(filename) {
		filename = filepath.Join(o.config.BaseDir, filename)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return fetchRRD(ctx, o.config.Command, filename, "", from, until)
}

func fetchRRD(ctx context.Context, command, filename, field string, from, until int64) (timeseries.Series, error) {
	data, err := fetchRRDData(ctx, command, filename, from, until)
	if err != nil {
		return timeseries.Series{}, err
	}
	return parseSeriesField(data, field)
}

func fetchRRDData(ctx context.Context, command, filename string, from, until int64) (string, error) {
	return readRRDCommand(ctx, command, "fetch", filename, "AVERAGE", "--start", strconv.FormatInt(from, 10), "--end", strconv.FormatInt(until, 10))
}

func readRRDCommand(ctx context.Context, command string, args ...string) (string, error) {
	return readRRDOutput(ctx, command, 32<<20, args...)
}

// readRRDOutput runs a read-only rrdtool command with bounded output and
// retries briefly when another process holds the RRD lock.
func readRRDOutput(ctx context.Context, command string, maxOutput int, args ...string) (string, error) {
	var output string
	err := retryLocked(ctx, args, func() (bool, error) {
		var locked bool
		var err error
		output, locked, err = readRRDOnce(ctx, command, maxOutput, args)
		return locked, err
	})
	return output, err
}

func readRRDOnce(ctx context.Context, command string, maxOutput int, args []string) (string, bool, error) {
	cmd := exec.CommandContext(ctx, command, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", false, fmt.Errorf("rrdtool %s stdout: %w", args[0], err)
	}
	var stderr limitedStderr
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return "", false, fmt.Errorf("rrdtool %s: %w", args[0], err)
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, int64(maxOutput)+1))
	if readErr != nil || len(data) > maxOutput {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if readErr != nil {
			return "", false, fmt.Errorf("read rrdtool %s: %w", args[0], readErr)
		}
		return "", false, fmt.Errorf("rrdtool %s response is too large", args[0])
	}
	err = cmd.Wait()
	if err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		detail := strings.TrimSpace(stderr.String())
		return "", lockContention(err, detail), fmt.Errorf("rrdtool %s: %w: %s", args[0], err, detail)
	}
	return string(data), false, nil
}

type limitedStderr struct {
	buffer    bytes.Buffer
	truncated bool
}

func (b *limitedStderr) Write(p []byte) (int, error) {
	const limit = 16 << 10
	remaining := limit - b.buffer.Len()
	if len(p) > remaining {
		b.truncated = true
		prefix := p[:remaining]
		_, _ = b.buffer.Write(prefix)
		return len(p), nil
	}
	return b.buffer.Write(p)
}

func (b *limitedStderr) String() string {
	text := b.buffer.String()
	if b.truncated {
		text += " [truncated]"
	}
	return text
}

func parseSeries(data string) (timeseries.Series, error) {
	return parseSeriesField(data, "")
}

func parseSeriesField(data, field string) (timeseries.Series, error) {
	lines := strings.Split(strings.TrimSpace(data), "\n")
	if len(lines) < 3 {
		return timeseries.Series{}, errors.New("RRD fetch requires at least two samples")
	}
	names := strings.Fields(lines[0])
	index := -1
	if field == "" {
		if len(names) != 1 {
			return timeseries.Series{}, errors.New("RRD fetch requires exactly one data source")
		}
		index = 0
	} else {
		for i, name := range names {
			if name == field {
				if index != -1 {
					return timeseries.Series{}, fmt.Errorf("duplicate RRD data source %q", field)
				}
				index = i
			}
		}
		if index == -1 {
			return timeseries.Series{}, fmt.Errorf("RRD data source %q not found", field)
		}
	}
	var result timeseries.Series
	var first, previous int64
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		stamp, raw, ok := strings.Cut(line, ":")
		if !ok {
			return timeseries.Series{}, fmt.Errorf("invalid RRD fetch row %q", line)
		}
		timestamp, err := strconv.ParseInt(strings.TrimSpace(stamp), 10, 64)
		values := strings.Fields(raw)
		if err != nil || len(values) != len(names) {
			return timeseries.Series{}, fmt.Errorf("invalid RRD fetch row %q", line)
		}
		value := math.NaN()
		switch strings.ToLower(values[index]) {
		case "nan", "+nan", "-nan":
		default:
			value, err = strconv.ParseFloat(values[index], 64)
			if err != nil || math.IsInf(value, 0) {
				return timeseries.Series{}, fmt.Errorf("invalid RRD value %q", values[index])
			}
		}
		switch len(result.Values) {
		case 0:
			first = timestamp
		case 1:
			if timestamp <= previous || (previous < 0 && timestamp > math.MaxInt64+previous) {
				return timeseries.Series{}, errors.New("invalid RRD fetch step")
			}
			result.Step = timestamp - previous
		default:
			if previous > math.MaxInt64-result.Step || timestamp != previous+result.Step {
				return timeseries.Series{}, errors.New("irregular RRD fetch timestamps")
			}
		}
		previous = timestamp
		result.Values = append(result.Values, value)
	}
	if len(result.Values) < 2 || first < math.MinInt64+result.Step {
		return timeseries.Series{}, errors.New("RRD fetch requires at least two regularly spaced samples")
	}
	result.From, result.Until = first-result.Step, previous
	return result, nil
}

// Output writes RRD files.
type Output struct {
	config Config
	ctx    context.Context
	mu     sync.Mutex
}

// New validates an RRD output.
func New(ctx context.Context, cfg Config) (*Output, error) {
	if cfg.Command == "" || cfg.Filename == "" || cfg.Field == "" || cfg.Step <= 0 || len(cfg.DataSources) == 0 || len(cfg.Archives) == 0 {
		return nil, errors.New("rrd requires a command, filename, field, positive step, data sources and archives")
	}
	if _, err := exec.LookPath(cfg.Command); err != nil {
		return nil, fmt.Errorf("rrdtool not found: %w", err)
	}
	return &Output{config: cfg, ctx: ctx}, nil
}

// Emit creates missing databases and writes each nonempty field value.
func (o *Output) Emit(msg message.Message) error {
	if math.IsNaN(msg.TS) || math.IsInf(msg.TS, 0) || msg.TS >= float64(math.MaxInt64) || msg.TS <= float64(math.MinInt64) {
		return errors.New("invalid RRD timestamp")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, row := range msg.Data {
		if row == nil {
			continue
		}
		filename, err := timeseries.Filename(o.config.Filename, o.config.Field, msg, row)
		if err != nil {
			return err
		}
		if !filepath.IsAbs(filename) {
			filename = filepath.Join(o.config.BaseDir, filename)
		}
		_, err = os.Stat(filename)
		if errors.Is(err, os.ErrNotExist) {
			args := []string{"create", filename, "--step", strconv.Itoa(o.config.Step)}
			args = append(args, o.config.DataSources...)
			args = append(args, o.config.Archives...)
			if err := o.run(args); err != nil {
				return err
			}
		} else if err != nil {
			return fmt.Errorf("stat RRD %q: %w", filename, err)
		}
		value := row[o.config.Field]
		if value == nil {
			continue
		}
		number, err := message.NumberOrBool(value)
		if errors.Is(err, message.ErrNotNumeric) {
			return fmt.Errorf("RRD field %q is not numeric", o.config.Field)
		}
		if err != nil {
			return fmt.Errorf("RRD field %q is not finite", o.config.Field)
		}
		point := fmt.Sprintf("%d:%.4f", int64(msg.TS), number)
		if err := o.run([]string{"update", filename, point}); err != nil {
			return err
		}
	}
	return nil
}

func (o *Output) run(args []string) error {
	if args[0] == "update" {
		return runUpdate(o.ctx, o.config.Command, args)
	}
	data, err := exec.CommandContext(o.ctx, o.config.Command, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("rrdtool %s: %w: %s", args[0], err, strings.TrimSpace(string(data)))
	}
	return nil
}
