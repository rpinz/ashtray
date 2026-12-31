package logparse

import (
	"math"
	"regexp"
	"testing"
	"time"
)

func TestTimestampOffsets(t *testing.T) {
	cfg := Config{Name: "log", Path: "test", MaxLines: 1000, Fields: map[string]Field{"value": {Parser: `value=(\d+)`, Type: "int"}}}
	cfg.TimeParser = &struct {
		Find   string `yaml:"find"`
		Format string `yaml:"format"`
	}{Format: "%Y-%m-%d %H:%M:%S.%f %z"}
	for _, tc := range []struct {
		offset string
		delta  float64
	}{
		{"Z", 0}, {"+0000", 0}, {"+00:00", 0},
		{"-05:30", 5.5 * 3600}, {"+012345", -(3600 + 23*60 + 45)},
		{"+01:23:45.123456", -(3600 + 23*60 + 45.123456)},
		{"-00:00:00.5", .5},
	} {
		timestamp := "2025-02-01 03:04:05.25 " + tc.offset
		cfg.TimeParser.Find = regexp.QuoteMeta(timestamp)
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		msg, ok, err := p.parseLine(timestamp + " value=42")
		want := float64(time.Date(2025, 2, 1, 3, 4, 5, 0, time.UTC).Unix()) + .25 + tc.delta
		if err != nil || !ok || math.Abs(msg.TS-want) > 1e-6 {
			t.Errorf("%s: %#v %v, want %v", tc.offset, msg, err, want)
		}
	}
	for _, offset := range []string{"z", "+2400", "+0060", "+01:0203", "+012:03", "+01:00:61"} {
		timestamp := "2025-02-01 03:04:05.25 " + offset
		cfg.TimeParser.Find = regexp.QuoteMeta(timestamp)
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok, err := p.parseLine(timestamp + " value=42"); err != nil || ok {
			t.Errorf("accepted invalid timezone %q: %v", offset, err)
		}
	}
	cfg.TimeParser.Format = "%Y %z %z"
	if _, err := New(cfg); err == nil {
		t.Fatal("duplicate timezone directives must be rejected")
	}
}
