package smokeping

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	perlConfigMaxBytes  = 8 << 20
	perlConfigMaxDepth  = 64
	perlConfigMaxNodes  = 250000
	perlConfigMaxString = 1 << 20
)

type perlConfigParser struct {
	input string
	pos   int
	nodes int
}

// parsePerlConfigData parses a bounded Data::Dumper subset without executing Perl.
// Numbers are kept as json.Number so that integer precision is not lost.
func parsePerlConfigData(input string) (map[string]any, error) {
	if len(input) > perlConfigMaxBytes {
		return nil, fmt.Errorf("Perl configuration exceeds byte limit")
	}
	p := perlConfigParser{input: input}
	p.space()
	if !p.take("$VAR1") {
		return nil, p.err("expected $VAR1 wrapper")
	}
	p.space()
	if !p.take("=") {
		return nil, p.err("expected assignment wrapper")
	}
	value, err := p.value(1)
	if err != nil {
		return nil, err
	}
	root, ok := value.(map[string]any)
	if !ok {
		return nil, p.err("expected root hash")
	}
	p.space()
	if !p.take(";") {
		return nil, p.err("expected terminating semicolon")
	}
	p.space()
	if p.pos != len(p.input) {
		return nil, p.err("unexpected trailing input")
	}
	return root, nil
}

func (p *perlConfigParser) err(message string) error {
	return fmt.Errorf("invalid Perl configuration at byte %d: %s", p.pos, message)
}

func (p *perlConfigParser) take(s string) bool {
	if strings.HasPrefix(p.input[p.pos:], s) {
		p.pos += len(s)
		return true
	}
	return false
}

func (p *perlConfigParser) space() {
	for p.pos < len(p.input) {
		switch p.input[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *perlConfigParser) node(depth int) error {
	if depth > perlConfigMaxDepth {
		return p.err("nesting limit exceeded")
	}
	p.nodes++
	if p.nodes > perlConfigMaxNodes {
		return p.err("node limit exceeded")
	}
	return nil
}

func (p *perlConfigParser) value(depth int) (any, error) {
	p.space()
	if err := p.node(depth); err != nil {
		return nil, err
	}
	if p.pos == len(p.input) {
		return nil, p.err("expected value")
	}
	switch p.input[p.pos] {
	case '{':
		return p.hash(depth)
	case '[':
		return p.array(depth)
	case '\'', '"':
		return p.string()
	case 'u':
		if p.take("undef") {
			return nil, nil
		}
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return p.number()
	}
	return nil, p.err("unsupported value")
}

func (p *perlConfigParser) hash(depth int) (map[string]any, error) {
	p.pos++
	result := make(map[string]any)
	for {
		p.space()
		if p.take("}") {
			return result, nil
		}
		if err := p.node(depth + 1); err != nil {
			return nil, err
		}
		if p.pos == len(p.input) || (p.input[p.pos] != '\'' && p.input[p.pos] != '"') {
			return nil, p.err("expected quoted hash key")
		}
		key, err := p.string()
		if err != nil {
			return nil, err
		}
		if _, exists := result[key]; exists {
			return nil, p.err("duplicate hash key")
		}
		p.space()
		if !p.take("=>") {
			return nil, p.err("expected hash arrow")
		}
		value, err := p.value(depth + 1)
		if err != nil {
			return nil, err
		}
		result[key] = value
		p.space()
		if p.take("}") {
			return result, nil
		}
		if !p.take(",") {
			return nil, p.err("expected hash separator")
		}
	}
}

func (p *perlConfigParser) array(depth int) ([]any, error) {
	p.pos++
	result := make([]any, 0)
	for {
		p.space()
		if p.take("]") {
			return result, nil
		}
		value, err := p.value(depth + 1)
		if err != nil {
			return nil, err
		}
		result = append(result, value)
		p.space()
		if p.take("]") {
			return result, nil
		}
		if !p.take(",") {
			return nil, p.err("expected array separator")
		}
	}
}

func (p *perlConfigParser) string() (string, error) {
	quote := p.input[p.pos]
	p.pos++
	var out strings.Builder
	for p.pos < len(p.input) {
		c := p.input[p.pos]
		p.pos++
		if c == quote {
			result := out.String()
			if !utf8.ValidString(result) {
				return "", p.err("string is not UTF-8")
			}
			return result, nil
		}
		if quote == '"' && (c == '$' || c == '@') {
			return "", p.err("interpolation is unsupported")
		}
		if c == '\\' {
			if p.pos == len(p.input) {
				return "", p.err("incomplete string escape")
			}
			c = p.input[p.pos]
			p.pos++
			if quote == '\'' {
				if c != '\\' && c != '\'' {
					return "", p.err("unsupported single-quoted escape")
				}
			} else {
				switch c {
				case '\\', '"', '$', '@':
				case 'n':
					c = '\n'
				case 'r':
					c = '\r'
				case 't':
					c = '\t'
				case 'f':
					c = '\f'
				case 'b':
					c = '\b'
				case 'a':
					c = '\a'
				case 'e':
					c = 0x1b
				case 'x':
					r, err := p.hexRune()
					if err != nil {
						return "", err
					}
					out.WriteRune(r)
					if out.Len() > perlConfigMaxString {
						return "", p.err("string limit exceeded")
					}
					continue
				default:
					return "", p.err("unsupported double-quoted escape")
				}
			}
		}
		out.WriteByte(c)
		if out.Len() > perlConfigMaxString {
			return "", p.err("string limit exceeded")
		}
	}
	return "", p.err("unterminated string")
}

func (p *perlConfigParser) hexRune() (rune, error) {
	if !p.take("{") {
		return 0, p.err("expected braced Unicode escape")
	}
	start := p.pos
	for p.pos < len(p.input) && ((p.input[p.pos] >= '0' && p.input[p.pos] <= '9') ||
		(p.input[p.pos] >= 'a' && p.input[p.pos] <= 'f') || (p.input[p.pos] >= 'A' && p.input[p.pos] <= 'F')) {
		p.pos++
	}
	digits := p.input[start:p.pos]
	if len(digits) == 0 || len(digits) > 6 || !p.take("}") {
		return 0, p.err("invalid Unicode escape")
	}
	n, err := strconv.ParseUint(digits, 16, 32)
	if err != nil || n > utf8.MaxRune || n >= 0xd800 && n <= 0xdfff {
		return 0, p.err("invalid Unicode code point")
	}
	return rune(n), nil
}

func (p *perlConfigParser) number() (json.Number, error) {
	start := p.pos
	p.take("-")
	if p.take("0") {
		if p.pos < len(p.input) && p.input[p.pos] >= '0' && p.input[p.pos] <= '9' {
			return "", p.err("invalid number")
		}
	} else if !p.digits() {
		return "", p.err("invalid number")
	}
	if p.take(".") && !p.digits() {
		return "", p.err("invalid fraction")
	}
	if p.take("e") || p.take("E") {
		if !p.take("+") {
			p.take("-")
		}
		if !p.digits() {
			return "", p.err("invalid exponent")
		}
	}
	if p.pos-start > 128 {
		return "", p.err("number limit exceeded")
	}
	return json.Number(p.input[start:p.pos]), nil
}

func (p *perlConfigParser) digits() bool {
	start := p.pos
	for p.pos < len(p.input) && p.input[p.pos] >= '0' && p.input[p.pos] <= '9' {
		p.pos++
	}
	return p.pos > start
}
