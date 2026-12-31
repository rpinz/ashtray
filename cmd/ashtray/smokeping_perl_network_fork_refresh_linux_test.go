//go:build linux

package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/app"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestPerlNetworkForkConfigRefresh(t *testing.T) {
	firstDNS, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer firstDNS.Close()
	secondDNS, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer secondDNS.Close()
	requests := make(chan int, 128)
	for index, server := range []net.PacketConn{firstDNS, secondDNS} {
		go func(index int, server net.PacketConn) {
			buffer := make([]byte, 4096)
			for {
				n, address, err := server.ReadFrom(buffer)
				if err != nil {
					return
				}
				if n >= 12 {
					response := append([]byte(nil), buffer[:n]...)
					response[2], response[3] = 0x81, 0x80
					_, _ = server.WriteTo(response, address)
					select {
					case requests <- index:
					default:
					}
				}
			}
		}(index, server)
	}
	dir := t.TempDir()
	local, secret := filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ AnotherDNS
*** Targets ***
probe = AnotherDNS
+ local
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(local, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	received := make(chan struct{}, 64)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		select {
		case received <- struct{}{}:
		default:
		}
		_, _ = fmt.Fprintln(w, "OK")
	}))
	defer receiver.Close()
	decode := func(generation, forks, port int) smokeping.PerlSenderConfiguration {
		t.Helper()
		wire := fmt.Sprintf(`$VAR1 = {
 '__last'=>%d,'General'=>{},'Database'=>{'step'=>1,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'AnotherDNS'=>{'forks'=>%d,'timeout'=>1,'port'=>%d,'mininterval'=>0}},
 'Targets'=>{'probe'=>'AnotherDNS','site'=>{'host'=>'127.0.0.1','lookup'=>'example.test'}}
};`, generation, forks, port)
		result, err := smokeping.DecodePerlSenderConfig(wire)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := decode(100, 2, firstDNS.LocalAddr().(*net.UDPAddr).Port)
	second := decode(101, 1, secondDNS.LocalAddr().(*net.UDPAddr).Port)
	cfg, err := app.LoadSmokePingPerlSenderConfiguration(dir, local, "agent1", first)
	if err != nil {
		t.Fatal(err)
	}
	configureLegacySmokeSender(&cfg, receiver.URL, "agent1", secret)
	output, err := smokeping.NewSlaveOutput(context.Background(), *cfg.SmokeSlave)
	if err != nil {
		t.Fatal(err)
	}
	if err := output.AcceptPerlSenderConfig(first); err != nil {
		t.Fatal(err)
	}
	var changed atomic.Bool
	fetch := func(_ context.Context, generation int64) (*smokeping.PerlSenderConfiguration, error) {
		if changed.Load() && generation == 100 {
			return &second, nil
		}
		return nil, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runPerlConfigSender(ctx, cfg, first, local, "agent1", 50*time.Millisecond, fetch, nil) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("sender stopped: %v", err)
		}
	}()
	deadline := time.After(8 * time.Second)
	firstRequest, firstDelivery, secondRequest := false, false, false
	for {
		select {
		case index := <-requests:
			if index == 0 {
				firstRequest = true
			} else {
				secondRequest = true
			}
		case <-received:
			if firstRequest && !changed.Load() {
				firstDelivery = true
				changed.Store(true)
			} else if firstDelivery && secondRequest {
				return
			}
		case <-deadline:
			t.Fatalf("fork refresh incomplete: first request=%v delivery=%v second request=%v", firstRequest, firstDelivery, secondRequest)
		}
	}
}
