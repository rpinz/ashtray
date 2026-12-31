package smokeping

import (
	"strings"
	"testing"
	"time"
)

func TestSenderFreshnessNativeSettings(t *testing.T) {
	for _, test := range []struct {
		setting string
		valid   bool
	}{
		{"sender_stale_after = 45\nsender_silence_alert = yes\n", true},
		{"sender_stale_after = 0\n", false},
		{"sender_stale_after = 2592001\n", false},
		{"sender_stale_after = 1.5\n", false},
		{"sender_silence_alert = maybe\n", false},
	} {
		cfg, err := Parse(strings.NewReader(strings.Replace(minimalConfig, "*** General ***",
			"*** General ***\n"+test.setting, 1)))
		if (err == nil) != test.valid {
			t.Errorf("settings %q: %v", test.setting, err)
		} else if test.valid && (cfg.SenderStaleAfter != 45*time.Second || !cfg.SenderSilenceAlert) {
			t.Errorf("settings not retained: %+v", cfg)
		}
	}
}
