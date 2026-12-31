// Package logexpr evaluates arithmetic expressions used by logparse fields.
package logexpr

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Eval evaluates numeric field references and Python-style arithmetic.
// Field values are atomic float64 operands; arbitrary Python is not supported.
func Eval(expression string, fields map[string]float64) (float64, error) {
	if len(expression) > 4096 {
		return 0, fmt.Errorf("arithmetic expression is too long")
	}
	p := parser{expression: expression, fields: fields}
	value, err := p.sum()
	if err != nil {
		return 0, err
	}
	p.space()
	if p.pos != len(p.expression) {
		return 0, fmt.Errorf("unexpected character %q at byte %d", p.expression[p.pos], p.pos)
	}
	return value, nil
}

type parser struct {
	expression string
	fields     map[string]float64
	pos        int
}

func (p *parser) space() {
	for p.pos < len(p.expression) && strings.ContainsRune(" \t\r\n", rune(p.expression[p.pos])) {
		p.pos++
	}
}

func (p *parser) consume(token string) bool {
	p.space()
	if strings.HasPrefix(p.expression[p.pos:], token) {
		p.pos += len(token)
		return true
	}
	return false
}

func finite(value float64) (float64, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, fmt.Errorf("arithmetic result is not finite")
	}
	return value, nil
}

func (p *parser) sum() (float64, error) {
	value, err := p.term()
	if err != nil {
		return 0, err
	}
	for {
		op := ""
		if p.consume("+") {
			op = "+"
		} else if p.consume("-") {
			op = "-"
		} else {
			return value, nil
		}
		right, err := p.term()
		if err != nil {
			return 0, err
		}
		if op == "+" {
			value, err = finite(value + right)
		} else {
			value, err = finite(value - right)
		}
		if err != nil {
			return 0, err
		}
	}
}

func (p *parser) term() (float64, error) {
	value, err := p.factor()
	if err != nil {
		return 0, err
	}
	for {
		p.space()
		if strings.HasPrefix(p.expression[p.pos:], "**") {
			return value, nil
		}
		op := ""
		for _, candidate := range []string{"//", "*", "/", "%"} {
			if p.consume(candidate) {
				op = candidate
				break
			}
		}
		if op == "" {
			return value, nil
		}
		right, err := p.factor()
		if err != nil {
			return 0, err
		}
		if (op == "/" || op == "//" || op == "%") && right == 0 {
			return 0, fmt.Errorf("division by zero")
		}
		switch op {
		case "*":
			value *= right
		case "/":
			value /= right
		case "//":
			value, _ = divmod(value, right)
		case "%":
			_, value = divmod(value, right)
		}
		value, err = finite(value)
		if err != nil {
			return 0, err
		}
	}
}

func divmod(left, right float64) (float64, float64) {
	mod := math.Mod(left, right)
	div := (left - mod) / right
	if mod != 0 {
		if math.Signbit(mod) != math.Signbit(right) {
			mod += right
			div--
		}
	} else {
		mod = math.Copysign(0, right)
	}
	if div == 0 {
		return math.Copysign(0, left/right), mod
	}
	floor := math.Floor(div)
	if div-floor > 0.5 {
		floor++
	}
	return floor, mod
}

func (p *parser) factor() (float64, error) {
	if p.consume("+") {
		return p.factor()
	}
	if p.consume("-") {
		value, err := p.factor()
		return -value, err
	}
	value, err := p.primary()
	if err != nil {
		return 0, err
	}
	if p.consume("**") {
		right, err := p.factor()
		if err != nil {
			return 0, err
		}
		return finite(math.Pow(value, right))
	}
	return value, nil
}

func (p *parser) primary() (float64, error) {
	p.space()
	if p.consume("(") {
		value, err := p.sum()
		if err != nil {
			return 0, err
		}
		if !p.consume(")") {
			return 0, fmt.Errorf("missing closing parenthesis")
		}
		return value, nil
	}
	if p.pos == len(p.expression) {
		return 0, fmt.Errorf("expected a number or field at byte %d", p.pos)
	}
	if p.expression[p.pos] == '{' {
		start := p.pos
		end := strings.IndexByte(p.expression[start+1:], '}')
		if end < 0 {
			return 0, fmt.Errorf("unclosed field reference at byte %d", start)
		}
		p.pos = start + end + 2
		name := p.expression[start+1 : p.pos-1]
		value, ok := p.fields[name]
		if !ok || name == "" {
			return 0, fmt.Errorf("unknown field %q", name)
		}
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return 0, fmt.Errorf("field %q is not finite", name)
		}
		return value, nil
	}
	start := p.pos
	for p.pos < len(p.expression) && (p.expression[p.pos] >= '0' && p.expression[p.pos] <= '9' || p.expression[p.pos] == '.') {
		p.pos++
	}
	if p.pos < len(p.expression) && (p.expression[p.pos] == 'e' || p.expression[p.pos] == 'E') {
		p.pos++
		if p.pos < len(p.expression) && (p.expression[p.pos] == '+' || p.expression[p.pos] == '-') {
			p.pos++
		}
		for p.pos < len(p.expression) && p.expression[p.pos] >= '0' && p.expression[p.pos] <= '9' {
			p.pos++
		}
	}
	text := p.expression[start:p.pos]
	if len(text) > 1 && text[0] == '0' && !strings.ContainsAny(text, ".eE") && strings.Trim(text, "0") != "" {
		return 0, fmt.Errorf("invalid decimal integer %q", text)
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid decimal number %q at byte %d", text, start)
	}
	return finite(value)
}
