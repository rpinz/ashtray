package smokeping

import (
	"context"
	"encoding/binary"
	"net"
	"os"
	"testing"
	"time"
)

func TestRealNFSping(t *testing.T) {
	command := os.Getenv("REAL_NFSPING")
	if command == "" {
		t.Skip("set REAL_NFSPING to an NFSping executable")
	}
	conn, err := net.ListenPacket("udp4", "127.0.0.2:2049")
	if err != nil {
		t.Skipf("local NFS fixture address unavailable: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	done := make(chan struct{})
	go func() {
		defer close(done)
		packet := make([]byte, 4096)
		for {
			n, addr, err := conn.ReadFrom(packet)
			if err != nil {
				return
			}
			if n < 24 || binary.BigEndian.Uint32(packet[12:16]) != 100003 || binary.BigEndian.Uint32(packet[20:24]) != 0 {
				continue
			}
			reply := make([]byte, 24)
			copy(reply[:4], packet[:4])
			binary.BigEndian.PutUint32(reply[4:8], 1)
			if _, err := conn.WriteTo(reply, addr); err != nil {
				return
			}
		}
	}()
	defer func() { _ = conn.Close(); <-done }()
	timeout := 300
	p := NFSpingProbe{Name: "nfs", Command: command, Host: "127.0.0.2", Count: 3, Interval: time.Second,
		MinIntervalMillis: 10, TimeoutMillis: &timeout}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	msg, err := p.Once(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Data[0]["loss"] != 0.0 || msg.Data[0]["median"] == nil {
		t.Fatalf("unexpected real NFSping result: %#v", msg.Data)
	}
}
