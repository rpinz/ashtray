package smokeping

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRealSipSak(t *testing.T) {
	command := os.Getenv("REAL_SIPSAK")
	if command == "" {
		t.Skip("set REAL_SIPSAK to test the real SIP client")
	}
	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buffer := make([]byte, 65535)
		for {
			n, address, err := server.ReadFrom(buffer)
			if err != nil {
				return
			}
			var headers []string
			for _, line := range strings.Split(string(buffer[:n]), "\r\n") {
				lower := strings.ToLower(line)
				for _, prefix := range []string{"via:", "from:", "to:", "call-id:", "cseq:"} {
					if strings.HasPrefix(lower, prefix) {
						headers = append(headers, line)
						break
					}
				}
			}
			response := "SIP/2.0 200 OK\r\n" + strings.Join(headers, "\r\n") + "\r\nContent-Length: 0\r\n\r\n"
			if _, err := server.WriteTo([]byte(response), address); err != nil {
				return
			}
		}
	}()
	defer func() { _ = server.Close(); <-done }()
	port := server.LocalAddr().(*net.UDPAddr).Port
	p := SipSakProbe{Name: "sip", Command: command, Host: "127.0.0.1", Count: 3, Interval: time.Second,
		Options: SipSakOptions{User: "alice", Port: port, Timeout: 3 * time.Second}}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if msg.Data[0]["loss"] != 0.0 || len(msg.Data[0]["data"].([]float64)) != 3 {
		t.Fatalf("real SIP measurements: %#v", msg)
	}
}
