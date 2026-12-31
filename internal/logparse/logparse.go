// Package logparse reads configured fields from an append-only log.
package logparse

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rpinz/ashtray/internal/interval"
	"github.com/rpinz/ashtray/internal/logexpr"
	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
)

// Field specifies how to parse and aggregate a log field.
type Field struct {
	Parser    string `yaml:"parser"`
	Type      string `yaml:"type"`
	Eval      string `yaml:"eval"`
	Aggregate string `yaml:"aggregate"`
}

// Config contains supported logparse settings.
type Config struct {
	Name      string           `yaml:"name"`
	Path      string           `yaml:"path"`
	Backlog   int              `yaml:"backlog"`
	MaxLines  int              `yaml:"max_lines"`
	Fields    map[string]Field `yaml:"fields"`
	Include   []string         `yaml:"include"`
	Exclude   []string         `yaml:"exclude"`
	Aggregate struct {
		Count int `yaml:"count"`
	} `yaml:"aggregate"`
	TimeParser *struct {
		Find   string `yaml:"find"`
		Format string `yaml:"format"`
	} `yaml:"time_parser"`
	BaseDir    string   `yaml:"-"`
	FieldOrder []string `yaml:"-"`
}

// Probe is a compiled log parser.
type Probe struct {
	cfg            Config
	fieldRegex     map[string]*regexp.Regexp
	include        []*regexp.Regexp
	exclude        []*regexp.Regexp
	keys           []string
	timeRegex      *regexp.Regexp
	timeLayout     string
	timeHasYear    bool
	timeLastHour12 bool
	timePattern    *regexp.Regexp
	pending        []message.Message
}

// New validates and compiles a log parser configuration.
func New(cfg Config) (*Probe, error) {
	if cfg.Name == "" || cfg.Path == "" || cfg.Backlog < 0 || cfg.MaxLines <= 0 || cfg.Aggregate.Count < 0 {
		return nil, errors.New("logparse requires name, path, nonnegative backlog/aggregate count and positive max_lines")
	}
	p := &Probe{cfg: cfg, fieldRegex: make(map[string]*regexp.Regexp)}
	for name, field := range cfg.Fields {
		if name == "" {
			return nil, errors.New("logparse field name cannot be empty")
		}
		switch field.Type {
		case "", "str", "int", "float", "bool", "interval", "elapsed":
		default:
			return nil, fmt.Errorf("field %q: unsupported type %q", name, field.Type)
		}
		switch field.Aggregate {
		case "", "sum", "avg", "eval":
		default:
			return nil, fmt.Errorf("field %q: unsupported aggregation %q", name, field.Aggregate)
		}
		if field.Aggregate == "eval" && field.Eval == "" {
			return nil, fmt.Errorf("field %q: aggregate eval requires an expression", name)
		}
		if field.Parser != "" {
			r, err := regexp.Compile(field.Parser)
			if err != nil {
				return nil, fmt.Errorf("field %q regex: %w", name, err)
			}
			if r.NumSubexp() < 1 {
				return nil, fmt.Errorf("field %q regex needs a capture group", name)
			}
			p.fieldRegex[name] = r
		}
		p.keys = append(p.keys, name)
	}
	if len(cfg.FieldOrder) == 0 {
		sort.Strings(p.keys)
	} else {
		if len(cfg.FieldOrder) != len(p.keys) {
			return nil, errors.New("logparse field order must include every field")
		}
		seen := make(map[string]bool, len(cfg.FieldOrder))
		for _, key := range cfg.FieldOrder {
			if _, ok := cfg.Fields[key]; !ok || seen[key] {
				return nil, fmt.Errorf("invalid logparse field order entry %q", key)
			}
			seen[key] = true
		}
		p.keys = append(p.keys[:0], cfg.FieldOrder...)
	}
	var err error
	if p.include, err = compilePatterns(cfg.Include); err != nil {
		return nil, fmt.Errorf("include regex: %w", err)
	}
	if p.exclude, err = compilePatterns(cfg.Exclude); err != nil {
		return nil, fmt.Errorf("exclude regex: %w", err)
	}
	if cfg.TimeParser != nil {
		if cfg.TimeParser.Find == "" || cfg.TimeParser.Format == "" {
			return nil, errors.New("time_parser requires find and format")
		}
		p.timeRegex, err = regexp.Compile(cfg.TimeParser.Find)
		if err != nil {
			return nil, fmt.Errorf("time_parser regex: %w", err)
		}
		p.timeLayout, p.timeHasYear, p.timeLastHour12, err = timeLayout(cfg.TimeParser.Format)
		if err != nil {
			return nil, err
		}
		p.timePattern, err = timestampPattern(cfg.TimeParser.Format)
		if err != nil {
			return nil, err
		}
	}
	return p, nil
}

func timestampPattern(format string) (*regexp.Regexp, error) {
	directives := map[byte]string{
		'Y': `[0-9]{4}`, 'y': `[0-9]{2}`, 'm': `[0-9]{1,2}`, 'd': `[0-9]{1,2}`,
		'H': `[0-9]{1,2}`, 'I': `(?:1[0-2]|0[1-9]|[1-9])`, 'M': `[0-9]{1,2}`, 'S': `[0-9]{1,2}`,
		'f': `(?P<fraction>[0-9]{1,6})`, 'p': `(?P<ampm>(?i:am|pm))`,
		'z': `(?P<timezone>Z|[+-](?:[01][0-9]|2[0-3])(?::[0-5][0-9](?::[0-5][0-9](?:\.[0-9]{1,6})?)?|[0-5][0-9](?:[0-5][0-9](?:\.[0-9]{1,6})?)?))`, '%': `%`,
		'b': `(?i:jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)`,
		'B': `(?i:january|february|march|april|may|june|july|august|september|october|november|december)`,
		'a': `(?i:mon|tue|wed|thu|fri|sat|sun)`,
		'A': `(?i:monday|tuesday|wednesday|thursday|friday|saturday|sunday)`,
	}
	var pattern strings.Builder
	pattern.WriteByte('^')
	foundFraction, foundAMPM, foundTimezone := false, false, false
	literals := 0
	for i := 0; i < len(format); i++ {
		if format[i] == '%' {
			i++
			if i >= len(format) {
				return nil, errors.New("incomplete time format directive")
			}
			directive, ok := directives[format[i]]
			if !ok {
				return nil, fmt.Errorf("unsupported time format directive %%%c", format[i])
			}
			if format[i] == 'f' {
				if foundFraction {
					return nil, errors.New("time_parser cannot contain multiple %f directives")
				}
				foundFraction = true
			}
			if format[i] == 'p' {
				if foundAMPM {
					return nil, errors.New("time_parser cannot contain multiple %p directives")
				}
				foundAMPM = true
			}
			if format[i] == 'z' {
				if foundTimezone {
					return nil, errors.New("time_parser cannot contain multiple %z directives")
				}
				foundTimezone = true
			}
			pattern.WriteString(directive)
		} else {
			r, size := utf8.DecodeRuneInString(format[i:])
			i += size - 1
			literal := regexp.QuoteMeta(string(r))
			if unicode.IsSpace(r) {
				for i+1 < len(format) {
					next, size := utf8.DecodeRuneInString(format[i+1:])
					if !unicode.IsSpace(next) {
						break
					}
					i += size
				}
				literal = `[\x{0009}-\x{000D}\x{001C}-\x{001F}\x{0085}\p{Z}]+`
			}
			fmt.Fprintf(&pattern, "(?P<literal%d>%s)", literals, literal)
			literals++
		}
	}
	pattern.WriteByte('$')
	return regexp.Compile(pattern.String())
}

func compilePatterns(patterns []string) ([]*regexp.Regexp, error) {
	result := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		r, err := regexp.Compile(pattern)
		if err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, nil
}

func timeLayout(format string) (string, bool, bool, error) {
	directives := map[byte]string{'Y': "2006", 'y': "06", 'm': "1", 'b': "Jan", 'B': "January", 'a': "Mon", 'A': "Monday", 'd': "2", 'H': "15", 'I': "3", 'p': "@mark@", 'M': "4", 'S': "5", 'f': "@frac@", 'z': "@zone@", '%': "%"}
	var result strings.Builder
	hasYear := false
	lastHour12 := false
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			r, size := utf8.DecodeRuneInString(format[i:])
			i += size - 1
			if unicode.IsSpace(r) {
				for i+1 < len(format) {
					next, size := utf8.DecodeRuneInString(format[i+1:])
					if !unicode.IsSpace(next) {
						break
					}
					i += size
				}
			}
			result.WriteString("@x@")
			continue
		}
		i++
		if i >= len(format) {
			return "", false, false, errors.New("incomplete time format directive")
		}
		value, ok := directives[format[i]]
		if !ok {
			return "", false, false, fmt.Errorf("unsupported time format directive %%%c", format[i])
		}
		hasYear = hasYear || format[i] == 'Y' || format[i] == 'y'
		if format[i] == 'I' || format[i] == 'H' {
			lastHour12 = format[i] == 'I'
		}
		result.WriteString(value)
	}
	return result.String(), hasYear, lastHour12, nil
}

func convert(value any, kind string) (any, error) {
	if kind == "bool" {
		switch v := value.(type) {
		case nil:
			return false, nil
		case string:
			return v != "", nil
		case bool:
			return v, nil
		case int:
			return v != 0, nil
		case int64:
			return v != 0, nil
		case float64:
			return v != 0, nil
		default:
			return nil, fmt.Errorf("cannot convert %T to bool", value)
		}
	}
	if value == nil || kind == "" {
		return value, nil
	}
	text := fmt.Sprint(value)
	switch kind {
	case "str":
		return text, nil
	case "int":
		if number, ok := value.(float64); ok {
			if math.IsNaN(number) || math.IsInf(number, 0) || number >= float64(math.MaxInt64) || number <= float64(math.MinInt64) {
				return nil, errors.New("integer is outside the supported range")
			}
			return int64(number), nil
		}
		return strconv.ParseInt(text, 10, 64)
	case "float":
		return strconv.ParseFloat(text, 64)
	case "interval", "elapsed":
		d, err := interval.Parse(text)
		return d.Seconds(), err
	default:
		return nil, fmt.Errorf("unsupported field type %q", kind)
	}
}

func eval(expression string, row map[string]any) (float64, error) {
	values := make(map[string]float64, len(row))
	for name, value := range row {
		switch v := value.(type) {
		case float64:
			values[name] = v
		case int:
			values[name] = float64(v)
		case int64:
			values[name] = float64(v)
		case bool:
			if v {
				values[name] = 1
			} else {
				values[name] = 0
			}
		}
	}
	return logexpr.Eval(expression, values)
}

func (p *Probe) parseLine(line string) (message.Message, bool, error) {
	if len(p.cfg.Fields) == 0 {
		return message.Message{}, false, nil
	}
	for _, pattern := range p.exclude {
		if pattern.MatchString(line) {
			return message.Message{}, false, nil
		}
	}
	if len(p.include) > 0 {
		matched := false
		for _, pattern := range p.include {
			matched = matched || pattern.MatchString(line)
		}
		if !matched {
			return message.Message{}, false, nil
		}
	}
	row := map[string]any{"path": p.cfg.Path}
	for _, key := range p.keys {
		field := p.cfg.Fields[key]
		if pattern := p.fieldRegex[key]; pattern != nil {
			matches := pattern.FindStringSubmatch(line)
			if matches == nil {
				return message.Message{}, false, nil
			}
			value, err := convert(matches[1], field.Type)
			if err != nil {
				return message.Message{}, false, nil
			}
			row[key] = value
		} else {
			row[key] = nil
		}
	}
	for _, key := range p.keys {
		field := p.cfg.Fields[key]
		if field.Eval != "" {
			value, err := eval(field.Eval, row)
			if err != nil {
				return message.Message{}, false, fmt.Errorf("field %q: %w", key, err)
			}
			row[key], err = convert(value, field.Type)
			if err != nil {
				return message.Message{}, false, fmt.Errorf("field %q: %w", key, err)
			}
		} else if field.Type == "bool" && p.fieldRegex[key] == nil {
			row[key] = false
		}
	}
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	if p.timeRegex != nil {
		found := p.timeRegex.FindString(line)
		if found == "" {
			return message.Message{}, false, nil
		}
		match := p.timePattern.FindStringSubmatchIndex(found)
		if match == nil {
			return message.Message{}, false, nil
		}
		// Literal placeholders keep Go's layout parser from interpreting Python literal text as directives.
		nanos, ampm, timezone := 0, "", ""
		for i := len(match) - 2; i >= 2; i -= 2 {
			start, end := match[i], match[i+1]
			if start < 0 {
				continue
			}
			name := p.timePattern.SubexpNames()[i/2]
			switch name {
			case "fraction":
				fraction := found[start:end]
				var err error
				nanos, err = strconv.Atoi(fraction + strings.Repeat("0", 9-len(fraction)))
				if err != nil {
					return message.Message{}, false, fmt.Errorf("invalid fractional timestamp: %w", err)
				}
				found = found[:start] + "@frac@" + found[end:]
			case "ampm":
				ampm = found[start:end]
				found = found[:start] + "@mark@" + found[end:]
			case "timezone":
				timezone = found[start:end]
				found = found[:start] + "@zone@" + found[end:]
			default:
				if strings.HasPrefix(name, "literal") {
					found = found[:start] + "@x@" + found[end:]
				}
			}
		}
		parsed, err := time.Parse(p.timeLayout, found)
		if err != nil || (p.timeHasYear && parsed.Year() == 0) {
			return message.Message{}, false, nil
		}
		var offsetFraction time.Duration
		if timezone != "" && timezone != "Z" {
			sign := 1
			if timezone[0] == '-' {
				sign = -1
			}
			parts := strings.SplitN(strings.ReplaceAll(timezone[1:], ":", ""), ".", 2)
			hours, _ := strconv.Atoi(parts[0][:2])
			minutes, _ := strconv.Atoi(parts[0][2:4])
			seconds := 0
			if len(parts[0]) == 6 {
				seconds, _ = strconv.Atoi(parts[0][4:6])
			}
			offset := sign * (hours*3600 + minutes*60 + seconds)
			if len(parts) == 2 {
				fraction, _ := strconv.Atoi(parts[1] + strings.Repeat("0", 9-len(parts[1])))
				offsetFraction = time.Duration(sign * fraction)
			}
			parsed = time.Date(parsed.Year(), parsed.Month(), parsed.Day(), parsed.Hour(), parsed.Minute(), parsed.Second(), parsed.Nanosecond(), time.FixedZone("", offset))
		}
		if p.timeLastHour12 {
			hour := parsed.Hour() % 12
			if strings.EqualFold(ampm, "pm") {
				hour += 12
			}
			parsed = time.Date(parsed.Year(), parsed.Month(), parsed.Day(), hour, parsed.Minute(), parsed.Second(), parsed.Nanosecond(), parsed.Location())
		}
		if !p.timeHasYear || parsed.Year() == 1900 {
			// Python strptime defaults to 1900, then replaces that year with the current year.
			if parsed.Month() == time.February && parsed.Day() == 29 {
				return message.Message{}, false, nil
			}
			parsed = time.Date(time.Now().Year(), parsed.Month(), parsed.Day(), parsed.Hour(), parsed.Minute(), parsed.Second(), parsed.Nanosecond(), parsed.Location())
		}
		parsed = parsed.Add(time.Duration(nanos) - offsetFraction)
		ts = float64(parsed.Unix()) + float64(parsed.Nanosecond())/float64(time.Second)
		row["ts"] = ts
	}
	return message.Message{Type: "logparse", Source: p.cfg.Name, TS: ts, Data: []map[string]any{row}}, true, nil
}

func (p *Probe) aggregate(msg message.Message) (*message.Message, error) {
	if p.cfg.Aggregate.Count == 0 {
		return &msg, nil
	}
	p.pending = append(p.pending, msg)
	if len(p.pending) < p.cfg.Aggregate.Count {
		return nil, nil
	}
	batch := p.pending
	p.pending = nil
	result := batch[0]
	row := make(map[string]any)
	for key, value := range batch[0].Data[0] {
		row[key] = value
	}
	for _, key := range p.keys {
		field := p.cfg.Fields[key]
		switch field.Aggregate {
		case "eval":
			continue
		case "":
			row[key] = batch[len(batch)-1].Data[0][key]
		case "sum", "avg":
			var total float64
			for _, msg := range batch {
				value, err := numeric(msg.Data[0][key])
				if err != nil {
					return nil, fmt.Errorf("field %q: %w", key, err)
				}
				total += value
			}
			if field.Aggregate == "avg" {
				total /= float64(len(batch))
			}
			row[key] = total
		}
	}
	for _, key := range p.keys {
		field := p.cfg.Fields[key]
		if field.Aggregate == "eval" {
			value, err := eval(field.Eval, row)
			if err != nil {
				return nil, fmt.Errorf("field %q aggregate: %w", key, err)
			}
			row[key] = value
		}
	}
	row["messages"] = len(batch)
	result.Data = []map[string]any{row}
	return &result, nil
}

func numeric(value any) (float64, error) {
	switch v := value.(type) {
	case int:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case bool:
		if v {
			return 1, nil
		}
		return 0, nil
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			return v, nil
		}
	}
	return 0, errors.New("value is not a finite number")
}

// Run tails the configured file and emits parsed records until cancelled.
func (p *Probe) Run(ctx context.Context, emit func(message.Message) error) error {
	if emit == nil {
		return errors.New("logparse output is required")
	}
	path := p.cfg.Path
	if !filepath.IsAbs(path) {
		path = filepath.Join(p.cfg.BaseDir, path)
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	offset := info.Size() - int64(p.cfg.Backlog)
	if offset < 0 {
		offset = 0
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	reader := bufio.NewReader(file)
	missing := false
	for {
		bytesRead := 0
		for bytesRead < p.cfg.MaxLines {
			if err := ctx.Err(); err != nil {
				return err
			}
			line, err := reader.ReadString('\n')
			bytesRead += len(line)
			if line != "" {
				msg, matched, parseErr := p.parseLine(line)
				if parseErr != nil {
					return parseErr
				}
				if matched {
					result, aggregateErr := p.aggregate(msg)
					if aggregateErr != nil {
						return aggregateErr
					}
					if result != nil {
						if emitErr := emit(*result); emitErr != nil {
							return fmt.Errorf("emit logparse result: %w", emitErr)
						}
					}
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					return fmt.Errorf("read log file: %w", err)
				}
				break
			}
		}
		current, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			if !missing {
				logging.Printf("ashtray.plugins.logparse", "WARNING", "logparse %s: log file %q is missing; waiting for replacement", p.cfg.Name, path)
				missing = true
			}
		} else if err != nil {
			return fmt.Errorf("stat log file: %w", err)
		} else if !os.SameFile(info, current) {
			if err := file.Close(); err != nil {
				return fmt.Errorf("close rotated log file: %w", err)
			}
			next, err := os.Open(path)
			if err != nil {
				return fmt.Errorf("open rotated log file: %w", err)
			}
			file = next
			info, err = file.Stat()
			if err != nil {
				return err
			}
			if _, err = file.Seek(0, io.SeekEnd); err != nil {
				return err
			}
			reader.Reset(file)
			missing = false
		} else {
			position, err := file.Seek(0, io.SeekCurrent)
			if err != nil {
				return fmt.Errorf("get log position: %w", err)
			}
			if current.Size() < position-int64(reader.Buffered()) {
				if _, err := file.Seek(0, io.SeekStart); err != nil {
					return fmt.Errorf("seek truncated log file: %w", err)
				}
				reader.Reset(file)
			}
			missing = false
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}
