package logparse

import (
	"regexp"
	"testing"
	"time"
)

func TestTimestampLiteralsAreNotGoDirectives(t *testing.T) {
	cfg := Config{Name: "log", Path: "test", MaxLines: 1000, Fields: map[string]Field{"value": {Parser: `value=(\d+)`, Type: "int"}}}
	for _, tc := range []struct {
		format, timestamp string
	}{
		{"PM epoch=1234 %Y-%m-%d %H:%M:%S", "PM epoch=1234 2024-01-02 03:04:05"},
		{"2006 PM %Y-%m-%d %H:%M:%S", "2006 PM 2024-01-02 03:04:05"},
		{"%%Y %Y-%m-%d %H:%M:%S", "%Y 2024-01-02 03:04:05"},
		{"%Y-%m-%d %H:%M:%S", "2024-01-02 \t 03:04:05"},
		{"%Y-%m-%d %H:%M:%S", "2024-01-02\u00a003:04:05"},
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
		want := float64(time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC).Unix())
		if err != nil || !ok || msg.TS != want {
			t.Errorf("%q: %#v %v, want %v", tc.format, msg, err, want)
		}
	}
}
