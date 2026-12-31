package smokeping

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTCPPingProbeCalibrationAndResults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tcpping")
	script := `#!/bin/sh
if [ "$1" != -C ] || [ "$2" != -x ]; then exit 3; fi
if [ "$3" = 1 ] && [ "$4" = localhost ]; then
  printf '64 bytes, 2 ms received\nsummary\navg: 1\n'
  exit 0
fi
if [ "$4" = offline ]; then echo 'offline : - - -'; exit 1; fi
if [ "$3" != 3 ] || [ "$4" != host.example ] || [ "$5" != 443 ]; then exit 3; fi
echo 'host.example : 4 - 2'
exit 1
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := TCPPingProbe{Name: "tcp", Command: path, Host: "host.example", Count: 3, Port: 443, Interval: time.Second}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	row := msg.Data[0]
	if row["loss"] != 1.0/3 || row["median"] != float64(8) || row["min"] != float64(4) || row["max"] != float64(8) {
		t.Fatalf("unexpected TCPPing result: %#v", row)
	}
	p.Host = "offline"
	msg, err = p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != float64(1) || msg.Data[0]["median"] != nil || msg.Data[0]["data"] == nil {
		t.Fatalf("TCPPing total loss: %#v %v", msg, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Once(ctx); err != context.Canceled {
		t.Fatalf("cancelled TCPPing: %v", err)
	}
}

func TestTCPPingConfigInheritance(t *testing.T) {
	config := strings.Replace(minimalConfig, "+ FPing\nbinary = /usr/bin/fping", "+ TCPPing\nbinary = /usr/bin/tcpping\npings = 4", 1)
	config = strings.Replace(config, "probe = FPing", "probe = TCPPing\nport = 443", 1)
	config = strings.Replace(config, "++ router\nhost = router.example.net\nmenu", "++ router\nhost = router.example.net\nport = 80\nmenu", 1)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Probes["TCPPing"].Pings != 4 || cfg.Targets[0].Port != 80 || cfg.Targets[1].Port != 443 {
		t.Fatalf("unexpected TCPPing config: %#v", cfg)
	}
	for _, invalid := range []string{
		strings.Replace(config, "port = 443", "port = 65536", 1),
		strings.Replace(config, "port = 443", "port = -1", 1),
		strings.Replace(config, "pings = 4", "timeout = 3", 1),
		strings.Replace(minimalConfig, "probe = FPing", "probe = FPing\nport = 80", 1),
	} {
		if _, err := Parse(strings.NewReader(invalid)); err == nil {
			t.Errorf("accepted invalid TCPPing config: %s", invalid)
		}
	}
}
