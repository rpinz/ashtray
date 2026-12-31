package smokeping

import (
	"strings"
	"testing"
	"time"
)

func TestFPingProcessTimeoutConfig(t *testing.T) {
	for _, name := range []string{"FPing", "FPing6", "RemoteFPing"} {
		for _, tc := range []struct {
			value string
			want  time.Duration
			bad   bool
		}{
			{"", 0, false},
			{"30", 30 * time.Second, false},
			{".125", 125 * time.Millisecond, false},
			{"0", 0, true},
			{"-1", 0, true},
			{"NaN", 0, true},
			{"30s", 0, true},
			{"0.0000000001", 0, true},
			{"99999999999999999999999", 0, true},
		} {
			t.Run(name+"/"+tc.value, func(t *testing.T) {
				extra := ""
				if tc.value != "" {
					extra = "\nprocess_timeout = " + tc.value
				}
				if name == "RemoteFPing" {
					extra += "\nrbinary = /usr/bin/fping\nrhost = example.com"
				}
				input := strings.ReplaceAll(minimalConfig, "FPing", name)
				input = strings.Replace(input, "binary = /usr/bin/fping", "binary = /usr/bin/fping\ntimeout = 1.5"+extra, 1)
				cfg, err := Parse(strings.NewReader(input))
				if tc.bad {
					if err == nil || !strings.Contains(err.Error(), "process_timeout") {
						t.Fatalf("invalid value %q: %v", tc.value, err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				got := cfg.Probes[name]
				if got.ProcessTimeout != tc.want || got.TimeoutMillis == nil || *got.TimeoutMillis != 1500 {
					t.Fatalf("%s options: %+v", name, got)
				}
			})
		}
	}
	input := strings.ReplaceAll(minimalConfig, "FPing", "NFSping")
	input = strings.Replace(input, "binary = /usr/bin/fping", "binary = /usr/bin/fping\nprocess_timeout = 30", 1)
	if _, err := Parse(strings.NewReader(input)); err == nil || !strings.Contains(err.Error(), "unsupported NFSping") {
		t.Fatalf("NFSping should reject process_timeout: %v", err)
	}
}
