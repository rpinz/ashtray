package smokeping

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestAnotherSSHResetAfterGreeting(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.AcceptTCP()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("SSH-2.0-test\r\n"))
		buf := make([]byte, 1024)
		_, _ = conn.Read(buf)
		_ = conn.SetLinger(0)
	}()
	p := AnotherSSHProbe{Name: "ssh", Host: "127.0.0.1", Count: 1, Interval: time.Second,
		Options: AnotherSSHOptions{Port: listener.Addr().(*net.TCPAddr).Port, Timeout: time.Second, Greeting: "SSH-test", Interval: "established"}}
	msg, err := p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != float64(0) {
		t.Fatalf("readable reset should count as a reply: %#v %v", msg, err)
	}
}
