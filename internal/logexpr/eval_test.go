package logexpr

import (
	"math"
	"testing"
)

func TestEval(t *testing.T) {
	tests := []struct {
		expression string
		fields     map[string]float64
		want       float64
	}{
		{"{blocks}/{elapsed}", map[string]float64{"blocks": 1000, "elapsed": 5}, 200},
		{"{int_val}*{float_val}", map[string]float64{"int_val": 123, "float_val": 1.23}, 151.29},
		{"-({value} + .5) * 2e1", map[string]float64{"value": 2}, -50},
		{"{x} / {x}", map[string]float64{"x": 4}, 1},
		{"-2 ** 2", nil, -4},
		{"2 ** -3 ** 2", nil, 1.0 / 512},
		{"-7 // 3", nil, -3},
		{"-7 % 3", nil, 2},
		{"7 % -3", nil, -2},
		{"1.0 // 0.1", nil, 9},
		{"{x} ** 2 + 5 % 3", map[string]float64{"x": -2}, 6},
	}
	for _, tt := range tests {
		t.Run(tt.expression, func(t *testing.T) {
			got, err := Eval(tt.expression, tt.fields)
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(got-tt.want) > 1e-9 {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEvalRejectsInvalidExpressions(t *testing.T) {
	tests := []struct {
		expression string
		fields     map[string]float64
	}{
		{"{missing}", nil},
		{"{x", map[string]float64{"x": 1}},
		{"{x} / 0", map[string]float64{"x": 1}},
		{"0 ** -1", nil},
		{"(-1) ** 0.5", nil},
		{"1 // 0", nil},
		{"1 % 0", nil},
		{"1 /* 2 */ + 3", nil},
		{"__import__('os')", nil},
		{"1 +", nil},
		{"1e309", nil},
		{"012", nil},
		{"{x}", map[string]float64{"x": math.Inf(1)}},
		{"1e308 * 1e308", nil},
	}
	for _, tt := range tests {
		t.Run(tt.expression, func(t *testing.T) {
			if _, err := Eval(tt.expression, tt.fields); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}
