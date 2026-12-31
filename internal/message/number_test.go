package message

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
)

func TestNumber(t *testing.T) {
	type sampleCount uint32
	type latency float64
	for _, value := range []any{
		int(5), int8(5), int16(5), int32(5), int64(5),
		uint(5), uint8(5), uint16(5), uint32(5), uint64(5), uintptr(5),
		float32(5), float64(5), json.Number("5"), sampleCount(5), latency(5),
	} {
		got, err := Number(value)
		if err != nil || got != 5 {
			t.Errorf("Number(%T(%v)) = %v, %v", value, value, got, err)
		}
	}
	for _, value := range []any{nil, true, "5", json.Number("+5"), json.Number("bad")} {
		if _, err := Number(value); !errors.Is(err, ErrNotNumeric) {
			t.Errorf("Number(%v): expected non-numeric error, got %v", value, err)
		}
	}
	for _, value := range []any{math.NaN(), math.Inf(1), float32(math.Inf(-1)), json.Number("1e9999")} {
		if _, err := Number(value); !errors.Is(err, ErrNotFinite) {
			t.Errorf("Number(%v): expected non-finite error, got %v", value, err)
		}
	}
	for _, tc := range []struct {
		value bool
		want  float64
	}{{false, 0}, {true, 1}} {
		if got, err := NumberOrBool(tc.value); err != nil || got != tc.want {
			t.Errorf("NumberOrBool(%v) = %v, %v", tc.value, got, err)
		}
	}
	type flag bool
	if got, err := NumberOrBool(flag(true)); err != nil || got != 1 {
		t.Errorf("NumberOrBool(named true) = %v, %v", got, err)
	}
}
