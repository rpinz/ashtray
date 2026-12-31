package smokeping

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestRealIRTT(t *testing.T) {
	command := os.Getenv("REAL_IRTT")
	if command == "" {
		t.Skip("set REAL_IRTT to an irtt executable")
	}
	ctx, cancel := context.WithCancel(context.Background())
	server := exec.CommandContext(ctx, command, "server", "-b", "127.0.0.1:0")
	stdout, err := server.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	var stderr boundedOutput
	server.Stderr = &stderr
	if err := server.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = server.Wait()
	}()
	address := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			line := scanner.Text()
			if _, addr, ok := strings.Cut(line, "starting IPv4 listener on "); ok {
				select {
				case address <- addr:
				default:
				}
			}
		}
	}()
	var host string
	select {
	case host = <-address:
	case <-time.After(5 * time.Second):
		t.Fatal("IRTT fixture server did not start")
	}
	for _, metric := range []string{"rtt", "send", "receive", "ipdv", "send_ipdv", "receive_ipdv"} {
		t.Run(metric, func(t *testing.T) {
			p := IRTTProbe{Name: "irtt", Command: command, Host: host, Count: 3, Interval: time.Second,
				Options: IRTTOptions{Metric: metric, SampleInterval: 50 * time.Millisecond}}
			if metric == "rtt" {
				p.Options.DSCP, p.Options.Length, p.Options.IPVersion = "0x2e", 100, "4"
				p.Options.LocalAddress, p.Options.Fill, p.Options.ServerFill = "127.0.0.1:0", "pattern:1234", "rand"
			}
			if err := p.CheckVersion(context.Background()); err != nil {
				t.Fatal(err)
			}
			msg, err := p.Once(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			loss, ok := msg.Data[0]["loss"].(float64)
			if !ok || loss < 0 || loss >= 1 || msg.Data[0]["median"] == nil {
				t.Fatalf("unexpected real IRTT result: %#v", msg.Data)
			}
		})
	}
}
