package smokeping

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// FormatPresentationTime formats the safe strftime subset supported by raw logs.
func FormatPresentationTime(format string, when time.Time) (string, error) {
	if format == "" || len(format) > 256 || !utf8.ValidString(format) || strings.IndexFunc(format, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("invalid presentation time format")
	}
	var result strings.Builder
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			result.WriteByte(format[i])
		} else {
			if i+1 == len(format) {
				return "", fmt.Errorf("incomplete presentation time directive")
			}
			part, err := rawLogSuffix(format[i:i+2], when)
			if err != nil {
				return "", fmt.Errorf("invalid presentation time directive: %w", err)
			}
			result.WriteString(part)
			i++
		}
		if result.Len() > 1024 {
			return "", fmt.Errorf("presentation time caption exceeds 1024 bytes")
		}
	}
	return result.String(), nil
}
