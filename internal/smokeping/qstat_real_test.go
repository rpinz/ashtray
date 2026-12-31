package smokeping

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRealQstatProbe(t *testing.T) {
	binary := os.Getenv("REAL_QSTAT")
	if binary == "" {
		t.Skip("set REAL_QSTAT to a quakestat executable")
	}
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		buffer := make([]byte, 4096)
		for {
			n, client, err := server.ReadFromUDP(buffer)
			if err != nil {
				return
			}
			if strings.Contains(string(buffer[:n]), "getinfo") {
				_, _ = server.WriteToUDP([]byte("\xff\xff\xff\xffstatusResponse\n\\hostname\\test\\mapname\\test\\protocol\\68\\clients\\0\\sv_maxclients\\16\\gamename\\baseq3\n"), client)
			}
		}
	}()
	defer func() {
		server.Close()
		<-done
	}()
	p := QstatProbe{Name: "q", Command: binary, Host: "127.0.0.1", Count: 3, Interval: 10 * time.Second,
		Options: QstatOptions{Game: "q3s", Port: strconv.Itoa(server.LocalAddr().(*net.UDPAddr).Port), Timeout: "2"}}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	msg, err := p.Once(ctx)
	if err != nil || msg.Data[0]["loss"] != 0.0 {
		t.Fatalf("real qstat measurement: %#v %v", msg.Data, err)
	}
}
