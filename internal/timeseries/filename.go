// Package timeseries contains shared time-series output helpers.
package timeseries

import (
	"fmt"
	"strings"

	"github.com/rpinz/ashtray/internal/message"
)

// Filename formats named fields from a probe message and one data row.
func Filename(format, field string, msg message.Message, row map[string]any) (string, error) {
	vars := map[string]any{"source": msg.Source, "field": field, "type": msg.Type}
	for key, value := range row {
		vars[key] = value
	}
	var out strings.Builder
	for i := 0; i < len(format); {
		switch format[i] {
		case '{':
			if i+1 < len(format) && format[i+1] == '{' {
				out.WriteByte('{')
				i += 2
				continue
			}
			end := strings.IndexByte(format[i+1:], '}')
			if end < 0 {
				return "", fmt.Errorf("unclosed filename field")
			}
			end += i + 1
			name := format[i+1 : end]
			value, ok := vars[name]
			if !ok {
				return "", fmt.Errorf("unknown filename field %q", name)
			}
			switch value := value.(type) {
			case bool:
				if value {
					out.WriteString("True")
				} else {
					out.WriteString("False")
				}
			case nil:
				out.WriteString("None")
			default:
				out.WriteString(fmt.Sprint(value))
			}
			i = end + 1
		case '}':
			if i+1 >= len(format) || format[i+1] != '}' {
				return "", fmt.Errorf("unmatched closing brace in filename")
			}
			out.WriteByte('}')
			i += 2
		default:
			out.WriteByte(format[i])
			i++
		}
	}
	return out.String(), nil
}
