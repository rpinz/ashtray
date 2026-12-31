package message

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strconv"
)

var (
	ErrNotNumeric = errors.New("not numeric")
	ErrNotFinite  = errors.New("not finite")
)

// Number converts a JSON-compatible numeric value to a finite float64.
func Number(value any) (float64, error) {
	var n float64
	switch v := value.(type) {
	case json.Number:
		if _, err := json.Marshal(v); err != nil {
			return 0, ErrNotNumeric
		}
		var err error
		n, err = v.Float64()
		if err != nil {
			if errors.Is(err, strconv.ErrRange) {
				return 0, ErrNotFinite
			}
			return 0, ErrNotNumeric
		}
	default:
		number := reflect.ValueOf(value)
		switch number.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			n = float64(number.Int())
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
			n = float64(number.Uint())
		case reflect.Float32, reflect.Float64:
			n = number.Float()
		default:
			return 0, ErrNotNumeric
		}
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, ErrNotFinite
	}
	return n, nil
}

// NumberOrBool also maps boolean values to zero or one.
func NumberOrBool(value any) (float64, error) {
	v := reflect.ValueOf(value)
	if v.Kind() == reflect.Bool {
		if v.Bool() {
			return 1, nil
		}
		return 0, nil
	}
	return Number(value)
}
