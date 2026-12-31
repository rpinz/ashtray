package smokeping

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestAnotherDNSIPv6(t *testing.T) {
	server, err := net.ListenPacket("udp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	defer server.Close()
	go func() {
		buf := make([]byte, 4096)
		n, addr, err := server.ReadFrom(buf)
		if err != nil || n < 12 {
			return
		}
		response := append([]byte(nil), buf[:n]...)
		response[2], response[3] = 0x81, 0x80
		_, _ = server.WriteTo(response, addr)
	}()
	opts, err := parseAnotherDNSOptions(map[string]string{"ipversion": "6", "mininterval": "0"}, "example.test")
	if err != nil {
		t.Fatal(err)
	}
	opts.Port = server.LocalAddr().(*net.UDPAddr).Port
	p := AnotherDNSProbe{Name: "dns", Host: "::1", Count: 1, Interval: time.Second, Options: opts}
	msg, err := p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != float64(0) {
		t.Fatalf("IPv6 DNS query failed: %#v %v", msg, err)
	}
}
