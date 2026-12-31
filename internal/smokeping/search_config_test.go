package smokeping

import (
	"strings"
	"testing"
)

func TestPresentationLiteralSearchConfig(t *testing.T) {
	for _, tc := range []struct {
		presentation string
		literal      bool
		valid        bool
	}{
		{"", false, true},
		{"*** Presentation ***\nliteralsearch = yes\n", true, true},
		{"*** Presentation ***\nliteralsearch = no\n", false, true},
		{"*** Presentation ***\nliteralsearch = true\n", false, false},
		{"*** Presentation ***\nliteralsearch = yes\nliteralsearch = no\n", false, false},
		{"*** Presentation ***\ntemplate = /tmp/template\n", false, true},
	} {
		cfg, err := Parse(strings.NewReader(tc.presentation + minimalConfig))
		if (err == nil) != tc.valid || (err == nil && cfg.LiteralSearch != tc.literal) {
			t.Errorf("presentation %q: literal=%v, error=%v", tc.presentation, cfg.LiteralSearch, err)
		}
	}
}
