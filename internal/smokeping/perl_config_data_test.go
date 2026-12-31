package smokeping

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestPerlConfigDataParser(t *testing.T) {
	input := `$VAR1 = {
		'text' => 'a\\b\'c
line', 'unicode' => "\x{263a}\$\@\\\"\n",
		'null' => undef, 'number' => -12.5e+2,
		'nested' => {'_table' => [['AVERAGE', '0.5']], '_varlist' => ['host',]},
	};`
	got, err := parsePerlConfigData(input)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"text": "a\\b'c\nline", "unicode": "☺$@\\\"\n", "null": nil,
		"number": json.Number("-12.5e+2"),
		"nested": map[string]any{
			"_table":   []any{[]any{"AVERAGE", "0.5"}},
			"_varlist": []any{"host"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected result: %#v", got)
	}
	for i := 0; i < len(input); i++ {
		if _, err := parsePerlConfigData(input[:i]); err == nil {
			t.Fatalf("accepted truncated input at byte %d", i)
		}
	}
}

func TestPerlConfigDataParserRejectsUnsafeInput(t *testing.T) {
	for name, input := range map[string]string{
		"wrong wrapper":        `$VAR2 = {};`,
		"root array":           `$VAR1 = [];`,
		"missing semicolon":    `$VAR1 = {}`,
		"extra statement":      `$VAR1 = {}; system('bad');`,
		"duplicate key":        `$VAR1 = {'a' => 1, "\x{61}" => 2};`,
		"unquoted key":         `$VAR1 = {a => 1};`,
		"alias":                `$VAR1 = {'a' => \$VAR1};`,
		"object":               `$VAR1 = {'a' => bless({}, 'Example')};`,
		"function call":        `$VAR1 = {'a' => do { 1 }};`,
		"single escape":        `$VAR1 = {'a' => '\n'};`,
		"double escape":        `$VAR1 = {'a' => "\q"};`,
		"unbraced hex":         `$VAR1 = {'a' => "\x41"};`,
		"unicode surrogate":    `$VAR1 = {'a' => "\x{d800}"};`,
		"unicode too high":     `$VAR1 = {'a' => "\x{110000}"};`,
		"unicode missing end":  `$VAR1 = {'a' => "\x{42"};`,
		"interpolation dollar": `$VAR1 = {'a' => "$secret"};`,
		"interpolation array":  `$VAR1 = {'a' => "@array"};`,
		"invalid utf8":         "$VAR1 = {'a' => '\xff'};",
		"bare negative":        `$VAR1 = {'a' => -};`,
		"leading zero":         `$VAR1 = {'a' => 01};`,
		"bad fraction":         `$VAR1 = {'a' => 1.};`,
		"bad exponent":         `$VAR1 = {'a' => 1e+};`,
		"number suffix":        `$VAR1 = {'a' => 1x};`,
		"extra comma":          `$VAR1 = {'a' => [1,,2]};`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parsePerlConfigData(input); err == nil {
				t.Fatal("invalid input was accepted")
			}
		})
	}
}

func TestPerlConfigDataParserLimits(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		valid bool
	}{
		{"string at limit", `$VAR1={'a'=>'` + strings.Repeat("x", perlConfigMaxString) + `'};`, true},
		{"string above limit", `$VAR1={'a'=>'` + strings.Repeat("x", perlConfigMaxString+1) + `'};`, false},
		{"depth at limit", `$VAR1={'a'=>` + strings.Repeat("[", perlConfigMaxDepth-2) + "undef" + strings.Repeat("]", perlConfigMaxDepth-2) + `};`, true},
		{"depth above limit", `$VAR1={'a'=>` + strings.Repeat("[", perlConfigMaxDepth-1) + "undef" + strings.Repeat("]", perlConfigMaxDepth-1) + `};`, false},
		{"nodes at limit", `$VAR1={'a'=>[` + strings.Repeat("0,", perlConfigMaxNodes-3) + `]};`, true},
		{"nodes above limit", `$VAR1={'a'=>[` + strings.Repeat("0,", perlConfigMaxNodes-2) + `]};`, false},
		{"bytes above limit", strings.Repeat(" ", perlConfigMaxBytes+1), false},
		{"number above limit", `$VAR1={'a'=>` + strings.Repeat("1", 129) + `};`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parsePerlConfigData(tc.input)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
		})
	}
}
