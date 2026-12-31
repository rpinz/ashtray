package web

import (
	"encoding/json"
	"testing"
)

func TestGraphFormatters(t *testing.T) {
	for _, tc := range []struct {
		value        any
		format, want string
	}{
		{json.Number("2.345"), ".2f bps", "2.35bps"},
		{1.5, "ms", "1.50ms"},
		{0.25, "pcnt", "25%"},
		{-1.9, "int", "-1"},
		{"ready", "pass state", "readystate"},
		{nil, ".2f", "-"},
	} {
		if err := ValidateGraphFormatter(tc.format); err != nil {
			t.Errorf("%q: %v", tc.format, err)
		}
		if got := formatGraphValue(tc.value, tc.format); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.format, got, tc.want)
		}
	}
}
