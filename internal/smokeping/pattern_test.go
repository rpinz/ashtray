package smokeping

import "testing"

func TestAlertPatterns(t *testing.T) {
	tests := []struct {
		kind, pattern string
		values        []AlertValue
		want          bool
	}{
		{"loss", "==0%,>20%,>=20%", []AlertValue{{Value: 0}, {Value: 40}, {Value: 20}}, true},
		{"loss", ">45%<=55%", []AlertValue{{Value: 55}}, true},
		{"loss", ">45%<=55%", []AlertValue{{Value: 45}}, false},
		{"rtt", "==S,==U", []AlertValue{{Startup: true}, {Unknown: true}}, true},
		{"rtt", "==S,==U", []AlertValue{{Startup: true}, {Value: 1}}, false},
		{"rtt", "==*,!=U,>=100", []AlertValue{{Unknown: true}, {Startup: true}, {Value: 100}}, true},
		{"rtt", "<10,>=100", []AlertValue{{Value: 5}}, false},
		{"rtt", "<10,>=100", []AlertValue{{Value: 5}, {Value: 100}, {Value: 1}}, false},
	}
	for _, tc := range tests {
		pattern, err := CompilePattern(tc.kind, tc.pattern)
		if err != nil {
			t.Fatalf("%s: %v", tc.pattern, err)
		}
		if got := pattern.Match(tc.values); got != tc.want {
			t.Errorf("%s matched %v; want %v", tc.pattern, got, tc.want)
		}
	}
}

func TestRejectUnsupportedAlertPatterns(t *testing.T) {
	for _, tc := range []struct{ kind, pattern string }{
		{"loss", ">20"}, {"rtt", ">20%"}, {"loss", ">1%,*65*,>1%"},
		{"loss", ">1%,*2*,>1%,*2*,>1%,*2*,>1%"},
		{"rtt", "!=S"}, {"rtt", ">U"}, {"rtt", "==*>=5"}, {"matcher", "CheckLoss()"},
		{"rtt", ""}, {"rtt", "1"}, {"loss", ">1%<2"},
	} {
		if _, err := CompilePattern(tc.kind, tc.pattern); err == nil {
			t.Errorf("accepted %q %q", tc.kind, tc.pattern)
		}
	}
}
