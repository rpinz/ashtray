//go:build linux

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestPerlNetworkForkFamiliesRuntime(t *testing.T) {
	for _, mode := range []string{"yes", "no"} {
		t.Run("concurrentprobes="+mode, func(t *testing.T) {
			dns, err := net.ListenPacket("udp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer dns.Close()
			go func() {
				buf := make([]byte, 4096)
				for {
					n, addr, err := dns.ReadFrom(buf)
					if err != nil {
						return
					}
					if n >= 12 {
						packet := append([]byte(nil), buf[:n]...)
						packet[2], packet[3] = 0x81, 0x80
						_, _ = dns.WriteTo(packet, addr)
					}
				}
			}()
			ssh, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ssh.Close()
			go func() {
				for {
					conn, err := ssh.Accept()
					if err != nil {
						return
					}
					_ = conn.SetDeadline(time.Now().Add(time.Second))
					_, _ = conn.Write([]byte("SSH-2.0-test\r\n"))
					buf := make([]byte, 1024)
					_, _ = conn.Read(buf)
					_ = conn.Close()
				}
			}()
			dir := t.TempDir()
			path := filepath.Join(dir, "config")
			local := fmt.Sprintf(`*** General ***
datadir = %s
concurrentprobes = %s
*** Database ***
step = 1
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ AnotherDNS
+ AnotherSSH
*** Targets ***
probe = AnotherDNS
+ local
host = localhost
`, filepath.Join(dir, "data"), mode)
			if err := os.WriteFile(path, []byte(local), 0600); err != nil {
				t.Fatal(err)
			}
			wire := fmt.Sprintf(`$VAR1 = {
 '__last'=>100, 'General'=>{'concurrentprobes'=>'%s'},
 'Database'=>{'step'=>1,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{
   'AnotherDNS'=>{'forks'=>2,'timeout'=>1,'port'=>%d,'mininterval'=>0},
   'AnotherSSH'=>{'forks'=>2,'timeout'=>1,'port'=>%d,'mininterval'=>0}},
 'Targets'=>{
   'dns1'=>{'probe'=>'AnotherDNS','host'=>'127.0.0.1','lookup'=>'example.test'},
   'dns2'=>{'probe'=>'AnotherDNS','host'=>'127.0.0.1','lookup'=>'example.test'},
   'ssh1'=>{'probe'=>'AnotherSSH','host'=>'127.0.0.1'},
   'ssh2'=>{'probe'=>'AnotherSSH','host'=>'127.0.0.1'}}
};`, mode, dns.LocalAddr().(*net.UDPAddr).Port, ssh.Addr().(*net.TCPAddr).Port)
			remote, err := smokeping.DecodePerlSenderConfig(wire)
			if err != nil {
				t.Fatal(err)
			}
			invalid := remote
			invalid.ForkTargetTimeouts = map[string]time.Duration{"dns1": 2 * time.Second}
			if _, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", invalid); err == nil {
				t.Fatal("accepted fork timeout inconsistent with target settings")
			}
			invalid.ForkTargetTimeouts = map[string]time.Duration{"unknown": time.Second}
			if _, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", invalid); err == nil {
				t.Fatal("accepted fork timeout for an unassigned target")
			}
			cfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent", remote)
			if err != nil || len(cfg.perlForkBatches) != 2 {
				t.Fatalf("fork network bootstrap: %v", err)
			}
			cfg.SmokeRRD = nil
			for name := range cfg.SmokeTargets {
				cfg.ProbeOutputs[name] = []string{"vodka"}
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			done := make(chan error, 1)
			go func() { done <- RunReady(ctx, listener, cfg, nil) }()
			t.Cleanup(func() { cancel(); <-done })
			client := &http.Client{Timeout: time.Second}
			pending := map[string]bool{"dns1": true, "dns2": true, "ssh1": true, "ssh2": true}
			for len(pending) > 0 && ctx.Err() == nil {
				for target := range pending {
					address := "http://" + listener.Addr().String() + "/graph_data?targets=all&source=" + smokeSourceID(target) + ".targets"
					resp, err := client.Get(address)
					if err != nil {
						continue
					}
					body, _ := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if graphHasZeroLoss(body, "127.0.0.1") {
						delete(pending, target)
					}

				}
				time.Sleep(25 * time.Millisecond)
			}
			if len(pending) != 0 {
				t.Fatalf("network fork families did not emit: %v", pending)
			}
		})
	}
}

func graphHasZeroLoss(body []byte, host string) bool {
	var graph struct {
		Data [][]map[string]any `json:"data"`
	}
	if json.Unmarshal(body, &graph) != nil {
		return false
	}
	for _, series := range graph.Data {
		for _, sample := range series {
			if sample["id"] == host && sample["loss"] == float64(0) {
				return true
			}
		}
	}
	return false
}
