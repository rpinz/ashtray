package fping

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSmokeProtocol(t *testing.T) {
	command := filepath.Join(t.TempDir(), "fping6")
	script := `#!/bin/sh
if [ "$#" -ne 8 ] || [ "$1" != "-C" ] || [ "$2" != "1" ] || [ "$3" != "-q" ] || [ "$4" != "-B1" ] || [ "$5" != "-r1" ] || [ "$6" != "-6" ] || [ "$7" != "-i10" ] || [ "$8" != "::1" ]; then
  exit 3
fi
printf '::1 : 1\n' >&2
`
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := Probe{Name: "ip6", Command: command, Hosts: []string{"::1"}, Count: 1, Period: 20, Interval: time.Second, SmokeMode: true, SmokeOptions: SmokeOptions{Protocol: "6"}}
	msg, err := p.Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["host"] != "::1" {
		t.Fatalf("FPing6 result: %#v: %v", msg, err)
	}
}
