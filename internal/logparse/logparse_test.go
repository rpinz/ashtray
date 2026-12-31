package logparse

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func testConfig() Config {
	cfg := Config{Name: "geth", Path: "geth.log", Backlog: 100, MaxLines: 1000}
	cfg.Fields = map[string]Field{
		"blocks":  {Parser: `blocks=(\d+)`, Type: "int", Aggregate: "sum"},
		"elapsed": {Parser: `elapsed=([\d\.]+)s`, Type: "float", Aggregate: "sum"},
		"bps":     {Eval: "{blocks}/{elapsed}", Type: "float", Aggregate: "eval"},
	}
	cfg.Aggregate.Count = 2
	return cfg
}

func TestParseAndAggregate(t *testing.T) {
	p, err := New(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	first, ok, err := p.parseLine("blocks=10 elapsed=2s")
	if err != nil || !ok || first.Data[0]["bps"] != 5.0 {
		t.Fatalf("unexpected first message %#v %v", first, err)
	}
	if result, err := p.aggregate(first); err != nil || result != nil {
		t.Fatalf("first aggregate = %#v %v", result, err)
	}
	second, ok, err := p.parseLine("blocks=20 elapsed=3s")
	if err != nil || !ok {
		t.Fatalf("unexpected second message %#v %v", second, err)
	}
	result, err := p.aggregate(second)
	if err != nil || result == nil || result.Data[0]["blocks"] != 30.0 ||
		result.Data[0]["elapsed"] != 5.0 || result.Data[0]["bps"] != 6.0 || result.Data[0]["messages"] != 2 {
		t.Fatalf("unexpected aggregate %#v %v", result, err)
	}
}

func TestArithmeticOperatorsInLogFields(t *testing.T) {
	cfg := testConfig()
	cfg.Fields["bps"] = Field{Eval: "{blocks} // {elapsed} + 2 ** 3", Type: "float", Aggregate: "eval"}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	first, ok, err := p.parseLine("blocks=10 elapsed=3s")
	if err != nil || !ok || first.Data[0]["bps"] != 11.0 {
		t.Fatalf("unexpected first message %#v: %v", first, err)
	}
	if _, err := p.aggregate(first); err != nil {
		t.Fatal(err)
	}
	second, ok, err := p.parseLine("blocks=20 elapsed=2s")
	if err != nil || !ok {
		t.Fatalf("unexpected second message %#v: %v", second, err)
	}
	result, err := p.aggregate(second)
	if err != nil || result == nil || result.Data[0]["bps"] != 14.0 {
		t.Fatalf("unexpected aggregate %#v: %v", result, err)
	}
}

func TestBooleanFieldsAndAggregation(t *testing.T) {
	cfg := Config{Name: "bool", Path: "test", MaxLines: 1000, Fields: map[string]Field{
		"flag":    {Parser: `flag=(\S*)`, Type: "bool", Aggregate: "sum"},
		"derived": {Eval: "{flag} * 2", Type: "bool"},
		"empty":   {Type: "bool"},
	}}
	cfg.Aggregate.Count = 2
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	first, ok, err := p.parseLine("flag=False")
	if err != nil || !ok || first.Data[0]["flag"] != true || first.Data[0]["derived"] != true || first.Data[0]["empty"] != false {
		t.Fatalf("unexpected truthy record %#v, %v", first, err)
	}
	if _, err := p.aggregate(first); err != nil {
		t.Fatal(err)
	}
	second, ok, err := p.parseLine("flag=")
	if err != nil || !ok || second.Data[0]["flag"] != false || second.Data[0]["derived"] != false {
		t.Fatalf("unexpected falsy record %#v, %v", second, err)
	}
	result, err := p.aggregate(second)
	if err != nil || result == nil || result.Data[0]["flag"] != 1.0 {
		t.Fatalf("unexpected boolean aggregate %#v, %v", result, err)
	}
}

func TestFiltersAndInvalidPatterns(t *testing.T) {
	cfg := testConfig()
	cfg.Include = []string{"include"}
	cfg.Exclude = []string{"exclude"}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"blocks=10 elapsed=2s", "include exclude blocks=10 elapsed=2s", "include missing"} {
		if _, ok, err := p.parseLine(line); err != nil || ok {
			t.Errorf("line %q unexpectedly matched: %v", line, err)
		}
	}
	cfg.Fields["blocks"] = Field{Parser: "(?<=x)(y)"}
	if _, err := New(cfg); err == nil {
		t.Fatal("expected unsupported regex error")
	}
}

func TestFractionalTimestampParsing(t *testing.T) {
	cfg := Config{Name: "log", Path: "test", MaxLines: 1000, Fields: map[string]Field{"value": {Parser: `value=(\d+)`, Type: "int"}}}
	cfg.TimeParser = &struct {
		Find   string `yaml:"find"`
		Format string `yaml:"format"`
	}{Find: `\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d+`, Format: "%Y-%m-%d %H:%M:%S.%f"}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	base := float64(time.Date(2018, 12, 12, 1, 2, 3, 0, time.UTC).Unix())
	for _, tc := range []struct {
		fraction string
		want     float64
	}{{"1", .1}, {"123", .123}, {"123456", .123456}} {
		msg, ok, err := p.parseLine("2018-12-12 01:02:03." + tc.fraction + " value=42")
		if err != nil || !ok || math.Abs(msg.TS-(base+tc.want)) > 1e-6 {
			t.Errorf("fraction %q: %#v %v", tc.fraction, msg, err)
		}
	}
	if _, ok, err := p.parseLine("2018-12-12 01:02:03.1234567 value=42"); err != nil || ok {
		t.Fatalf("fraction longer than six digits matched: %v %v", ok, err)
	}
}

func TestTimestampParsingWithUnpaddedFields(t *testing.T) {
	cfg := Config{Name: "log", Path: "test", MaxLines: 1000, Fields: map[string]Field{"value": {Parser: `value=(\d+)`, Type: "int"}}}
	for _, tc := range []struct {
		format, line string
		fraction     float64
	}{
		{"%Y-%m-%d %H:%M:%S", "2024-1-2 3:4:5 value=42", 0},
		{"%Y-%m-%d %H:%M:%S.%f", "2024-1-2 3:4:5.1 value=42", .1},
	} {
		cfg.TimeParser = &struct {
			Find   string `yaml:"find"`
			Format string `yaml:"format"`
		}{Find: `\S+ \S+`, Format: tc.format}
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		msg, ok, err := p.parseLine(tc.line)
		want := float64(time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC).Unix()) + tc.fraction
		if err != nil || !ok || math.Abs(msg.TS-want) > 1e-6 {
			t.Errorf("format %q: %#v %v", tc.format, msg, err)
		}
	}
}

func TestTimestampRejectsUnspecifiedFractionAndYearZero(t *testing.T) {
	cfg := Config{Name: "log", Path: "test", MaxLines: 1000, Fields: map[string]Field{"value": {Parser: `value=(\d+)`, Type: "int"}}}
	cfg.TimeParser = &struct {
		Find   string `yaml:"find"`
		Format string `yaml:"format"`
	}{Find: `\S+ \S+`, Format: "%Y-%m-%d %H:%M:%S"}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"2024-01-02 03:04:05.1 value=42", "0000-01-02 03:04:05 value=42"} {
		if _, ok, err := p.parseLine(line); err != nil || ok {
			t.Errorf("unexpected timestamp match for %q: %v", line, err)
		}
	}
}

func TestTimestampDefaultYearMatchesPython(t *testing.T) {
	cfg := Config{Name: "log", Path: "test", MaxLines: 1000, Fields: map[string]Field{"value": {Parser: `value=(\d+)`, Type: "int"}}}
	cfg.TimeParser = &struct {
		Find   string `yaml:"find"`
		Format string `yaml:"format"`
	}{Find: `\S+ \S+`, Format: "%Y-%m-%d %H:%M:%S"}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	msg, ok, err := p.parseLine("1900-01-02 03:04:05 value=42")
	if err != nil || !ok || time.Unix(int64(msg.TS), 0).UTC().Year() != time.Now().Year() {
		t.Fatalf("explicit default year: %#v %v", msg, err)
	}
	cfg.TimeParser.Format = "%m-%d %H:%M:%S"
	p, err = New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := p.parseLine("02-29 03:04:05 value=42"); err != nil || ok {
		t.Fatalf("leap day without a year must be rejected: %v %v", ok, err)
	}
}

func TestTimestampMonthNamesAndTwoDigitYears(t *testing.T) {
	cfg := Config{Name: "log", Path: "test", MaxLines: 1000, Fields: map[string]Field{"value": {Parser: `value=(\d+)`, Type: "int"}}}
	for _, tc := range []struct {
		format, date string
		year         int
	}{
		{"%b %d %H:%M:%S", "jAn  2 03:04:05", time.Now().Year()},
		{"%a %b %d %y %H:%M:%S", "tUE Jan 2 24 03:04:05", 2024},
		{"%A %B %d %y %H:%M:%S", "TUESDAY JANUARY 2 24 03:04:05", 2024},
		{"%B %d %y %H:%M:%S.%f", "JANUARY 2 68 3:4:5.1", 2068},
		{"%b %d %y %H:%M:%S", "Jan 2 69 03:04:05", 1969},
	} {
		cfg.TimeParser = &struct {
			Find   string `yaml:"find"`
			Format string `yaml:"format"`
		}{Find: regexp.QuoteMeta(tc.date), Format: tc.format}
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		msg, ok, err := p.parseLine(tc.date + " value=42")
		if err != nil || !ok {
			t.Fatalf("format %q: %#v %v", tc.format, msg, err)
		}
		parsed := time.Unix(int64(msg.TS), 0).UTC()
		if parsed.Year() != tc.year || parsed.Month() != time.January || parsed.Day() != 2 || parsed.Hour() != 3 || parsed.Minute() != 4 || parsed.Second() != 5 {
			t.Errorf("format %q: unexpected timestamp %s", tc.format, parsed)
		}
	}
}

func TestFractionalTimestampFormatValidation(t *testing.T) {
	cfg := Config{Name: "log", Path: "test", MaxLines: 1000, Fields: map[string]Field{"value": {Parser: `value=(\d+)`, Type: "int"}}}
	cfg.TimeParser = &struct {
		Find   string `yaml:"find"`
		Format string `yaml:"format"`
	}{Find: `.*? UTC`, Format: "%Y-%m-%d %H:%M:%S,%f UTC"}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	msg, ok, err := p.parseLine("2018-12-12 01:02:03,12 UTC value=42")
	if err != nil || !ok || math.Abs(msg.TS-(float64(time.Date(2018, 12, 12, 1, 2, 3, 0, time.UTC).Unix())+.12)) > 1e-6 {
		t.Fatalf("comma timestamp: %#v %v", msg, err)
	}
	cfg.TimeParser.Format = "%%f %Y"
	if _, err := New(cfg); err != nil {
		t.Fatalf("escaped percent is not a fractional directive: %v", err)
	}
	for _, format := range []string{"%S.%f.%f"} {
		cfg.TimeParser.Format = format
		if _, err := New(cfg); err == nil {
			t.Errorf("expected unsupported format error for %q", format)
		}
	}

}

func TestFractionalTimestampOutsideSeconds(t *testing.T) {
	cfg := Config{Name: "log", Path: "test", MaxLines: 1000, Fields: map[string]Field{"value": {Parser: `value=(\d+)`, Type: "int"}}}
	for _, tc := range []struct {
		format, timestamp string
		want              time.Time
	}{
		{"%f %Y-%m-%d %H:%M:%S", "1 2024-01-02 03:04:05", time.Date(2024, 1, 2, 3, 4, 5, 100000000, time.UTC)},
		{"%Y %f", "2024 123", time.Date(2024, 1, 1, 0, 0, 0, 123000000, time.UTC)},
		{"%S.%f%Y", "05.1202024", time.Date(2024, 1, 1, 0, 0, 5, 120000000, time.UTC)},
		{"%%S.%f %Y", "%S.5 2024", time.Date(2024, 1, 1, 0, 0, 0, 500000000, time.UTC)},
	} {
		cfg.TimeParser = &struct {
			Find   string `yaml:"find"`
			Format string `yaml:"format"`
		}{Find: regexp.QuoteMeta(tc.timestamp), Format: tc.format}
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		msg, ok, err := p.parseLine(tc.timestamp + " value=42")
		want := float64(tc.want.Unix()) + float64(tc.want.Nanosecond())/1e9
		if err != nil || !ok || math.Abs(msg.TS-want) > 1e-6 {
			t.Errorf("%q: got %#v %v, want %v", tc.format, msg, err, tc.want)
		}
	}
}

func TestTimestampParsing(t *testing.T) {
	cfg := Config{Name: "log", Path: "test", MaxLines: 1000, Fields: map[string]Field{"value": {Parser: `value=(\d+)`, Type: "int"}}}
	cfg.TimeParser = &struct {
		Find   string `yaml:"find"`
		Format string `yaml:"format"`
	}{Find: `\d\d\d\d.\d\d.\d\d \d\d:\d\d:\d\d`, Format: "%Y.%m.%d %H:%M:%S"}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	msg, ok, err := p.parseLine("2018.12.12 01:02:03 value=42")
	if err != nil || !ok || int64(msg.TS) != time.Date(2018, 12, 12, 1, 2, 3, 0, time.UTC).Unix() {
		t.Fatalf("unexpected timestamp %v %v", msg.TS, err)
	}
}

func TestRunFollowsTruncation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "log")
	if err := os.WriteFile(path, []byte("value=123456\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Name: "log", Path: path, Backlog: 100, MaxLines: 1000, Fields: map[string]Field{"value": {Parser: `value=(\d+)`, Type: "int"}}}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan error, 1)
	values := make(chan int64, 2)
	go func() {
		done <- p.Run(ctx, func(msg message.Message) error {
			values <- msg.Data[0]["value"].(int64)
			return nil
		})
	}()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("run: %v", err)
		}
	}()
	select {
	case value := <-values:
		if value != 123456 {
			t.Fatalf("unexpected first value %d", value)
		}
	case <-ctx.Done():
		t.Fatal("did not read initial backlog")
	}
	if err := os.WriteFile(path, []byte("value=1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case value := <-values:
		if value != 1 {
			t.Fatalf("unexpected value after truncation: %d", value)
		}
	case <-ctx.Done():
		t.Fatal("did not read truncated file")
	}
}

func TestRunReadsBacklog(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "geth.log")
	if err := os.WriteFile(path, []byte("blocks=10 elapsed=2s\nblocks=20 elapsed=3s\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.BaseDir = dir
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var got message.Message
	err = p.Run(ctx, func(msg message.Message) error {
		got = msg
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || len(got.Data) != 1 || got.Data[0]["bps"] != 6.0 {
		t.Fatalf("unexpected output %#v: %v", got, err)
	}
}
