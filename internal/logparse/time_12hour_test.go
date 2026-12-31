package logparse

import (
	"math"
	"regexp"
	"testing"
	"time"
)

func TestTwelveHourTimestamps(t *testing.T) {
	cfg := Config{Name: "log", Path: "test", MaxLines: 1000, Fields: map[string]Field{"value": {Parser: `value=(\d+)`, Type: "int"}}}
	for _, tc := range []struct {
		format, timestamp string
		hour              int
		fraction          float64
	}{
		{"%I %Y", "12 2024", 0, 0},
		{"%I %p %Y", "12 aM 2024", 0, 0},
		{"%I %p %Y", "12 PM 2024", 12, 0},
		{"%I %p %Y", "7 pm 2024", 19, 0},
		{"%H %p %Y", "7 pm 2024", 7, 0},
		{"%I %H %p %Y", "3 14 PM 2024", 14, 0},
		{"%H %I %p %Y", "14 3 PM 2024", 15, 0},
		{"%f %I %p %Y", "2 7 pm 2024", 19, .2},
		{"%I %p %f %Y", "7 pm 2 2024", 19, .2},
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
		want := float64(time.Date(2024, 1, 1, tc.hour, 0, 0, 0, time.UTC).Unix()) + tc.fraction
		if err != nil || !ok || math.Abs(msg.TS-want) > 1e-6 {
			t.Errorf("%q %q: %#v %v, want %v", tc.format, tc.timestamp, msg, err, want)
		}
	}
	cfg.TimeParser.Format = "%I %p %p"
	if _, err := New(cfg); err == nil {
		t.Fatal("duplicate AM/PM directives must be rejected")
	}
	cfg.TimeParser.Format = "%I %Y"
	for _, invalid := range []string{"00 2024", "13 2024"} {
		cfg.TimeParser.Find = regexp.QuoteMeta(invalid)
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok, err := p.parseLine(invalid + " value=42"); err != nil || ok {
			t.Errorf("accepted invalid 12-hour time %q: %v", invalid, err)
		}
	}
	cfg.TimeParser.Format = "%Y-%m-%d %I:%M:%S.%f %p"
	cfg.TimeParser.Find = `2024-01-02 07:04:05.123456 PM`
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	msg, ok, err := p.parseLine("2024-01-02 07:04:05.123456 PM value=42")
	want := float64(time.Date(2024, 1, 2, 19, 4, 5, 0, time.UTC).Unix()) + .123456
	if err != nil || !ok || math.Abs(msg.TS-want) > 1e-6 {
		t.Fatalf("complete 12-hour timestamp: %#v %v", msg, err)
	}
}
