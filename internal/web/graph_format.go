package web

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/rpinz/ashtray/internal/logging"
)

// GraphField describes a value displayed for a graph point.
type GraphField struct {
	Field, Label, Formatter string
}

// GraphPresentation describes supported graph value formatting.
type GraphPresentation struct {
	FormatY    string
	Popover    []GraphField
	HasPopover bool
}

func cloneGraphPresentation(presentation *GraphPresentation) *GraphPresentation {
	if presentation == nil {
		return nil
	}
	copy := *presentation
	copy.Popover = append([]GraphField(nil), presentation.Popover...)
	return &copy
}

// ValidateGraphFormatter checks the supported graphsrv formatter subset.
func ValidateGraphFormatter(format string) error {
	if format == "" {
		return nil
	}
	parts := strings.Fields(format)
	if len(parts) == 0 || len(parts) > 2 {
		return fmt.Errorf("unsupported graph formatter %q", format)
	}
	switch parts[0] {
	case "ms", "pcnt", "int", "pass":
		return nil
	}
	if len(parts[0]) == 3 && parts[0][0] == '.' && parts[0][1] >= '0' && parts[0][1] <= '9' && parts[0][2] == 'f' {
		return nil
	}
	return fmt.Errorf("unsupported graph formatter %q", format)
}

func formatGraphValue(value any, format string) string {
	if value == nil {
		return "-"
	}
	if format == "" {
		return fmt.Sprint(value)
	}
	if err := ValidateGraphFormatter(format); err != nil {
		logging.Printf("vodka", "WARNING", "%v", err)
		return fmt.Sprint(value)
	}
	parts := strings.Fields(format)
	suffix := ""
	if len(parts) > 1 {
		suffix = parts[1]
	}
	if parts[0] == "pass" {
		return fmt.Sprint(value) + suffix
	}
	n, err := number(value)
	if err != nil {
		return "-" + suffix
	}
	switch parts[0] {
	case "ms":
		return strconv.FormatFloat(n, 'f', 2, 64) + "ms" + suffix
	case "pcnt":
		return strconv.FormatFloat(n*100, 'f', 0, 64) + "%" + suffix
	case "int":
		return strconv.FormatFloat(math.Trunc(n), 'f', 0, 64) + suffix
	default:
		return strconv.FormatFloat(n, 'f', int(parts[0][1]-'0'), 64) + suffix
	}
}
