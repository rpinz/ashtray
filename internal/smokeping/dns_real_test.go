package smokeping

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestDNSProbeRealDig(t *testing.T) {
	dig, err := exec.LookPath("dig")
	if err != nil {
		t.Skip("dig unavailable")
	}
	server, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, err := server.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 12 {
				continue
			}
			response := append([]byte(nil), buf[:n]...)
			response[2], response[3] = 0x81, 0x80
			response[6], response[7], response[8], response[9], response[10], response[11] = 0, 0, 0, 0, 0, 0
			_, _ = server.WriteTo(response, addr)
		}
	}()
	wrapper := filepath.Join(t.TempDir(), "dig")
	text := fmt.Sprintf("#!/bin/sh\nexec %q -p %d \"$@\"\n", dig, server.LocalAddr().(*net.UDPAddr).Port)
	if err := os.WriteFile(wrapper, []byte(text), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	msg, err := (DNSProbe{Name: "dns", Command: wrapper, Host: "127.0.0.1", Lookup: "www.example", Server: "127.0.0.1", Count: 3, Interval: time.Second}).Once(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Data[0]["loss"] != float64(0) || msg.Data[0]["median"] == nil {
		t.Fatalf("real dig result: %#v", msg)
	}
}
