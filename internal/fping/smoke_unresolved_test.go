package fping

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSmokeResolutionFailureBecomesLoss(t *testing.T) {
	command := filepath.Join(t.TempDir(), "fping")
	script := `#!/bin/sh
printf 'notice'
printf 'invalid.invalid: Name or service not known\ninvalid.invalid: Name or service not known\n' >&2
exit 2
`
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, stdout := range []bool{false, true} {
		p := Probe{Name: "latency", Command: command, Hosts: []string{"invalid.invalid"}, Count: 3, Period: 20,
			Interval: time.Second, SmokeMode: true, SmokeMedian: true, SmokeOptions: SmokeOptions{UseStdout: stdout}}
		msg, err := p.Once(context.Background())
		if err != nil || len(msg.Data) != 1 {
			t.Fatalf("usestdout=%v: %#v %v", stdout, msg, err)
		}
		row := msg.Data[0]
		samples, ok := row["data"].([]float64)
		if row["host"] != "invalid.invalid" || row["loss"] != float64(1) ||
			row["cnt"] != 3 || !ok || len(samples) != 0 || row["median"] != nil {
			t.Fatalf("unexpected unresolved host result: %#v", row)
		}
	}
}
