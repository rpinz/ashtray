package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSmokePingSendEmailRuntime(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}

	smtp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer smtp.Close()
	failing, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer failing.Close()
	go func() {
		for {
			conn, err := failing.Accept()
			if err != nil {
				return
			}
			fmt.Fprint(conn, "554 unavailable\r\n")
			conn.Close()
		}
	}()
	go func() {
		for {
			conn, err := smtp.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				fmt.Fprint(conn, "220 mock\r\n")
				r := bufio.NewReader(conn)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO"):
						fmt.Fprint(conn, "250 mock\r\n")
					case strings.HasPrefix(line, "MAIL"), strings.HasPrefix(line, "RCPT"):
						fmt.Fprint(conn, "250 ok\r\n")
					case strings.HasPrefix(line, "DATA"):
						fmt.Fprint(conn, "354 go\r\n")
						for {
							line, err = r.ReadString('\n')
							if err != nil {
								return
							}
							if line == ".\r\n" {
								break
							}
						}
						fmt.Fprint(conn, "250 accepted\r\n")
					case strings.HasPrefix(line, "QUIT"):
						fmt.Fprint(conn, "221 bye\r\n")
						return
					}
				}
			}()
		}
	}()
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Slaves ***
secrets = secrets
+ agent1
display_name = First
color = 112233
+ agent2
display_name = Second
color = aabbcc
*** Probes ***
+ SendEmail
from = a@example.test
to = b@example.test
*** Targets ***
probe = SendEmail
port = %d
slaves = agent1
pings = 4
+ site
host = 127.0.0.1
+ failed
host = 127.0.0.1
port = %d
`, filepath.Join(dir, "data"), smtp.Addr().(*net.TCPAddr).Port, failing.Addr().(*net.TCPAddr).Port)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	sender, err := LoadSmokePingSenderConfig(dir, path, nil, "agent1")
	if err != nil || len(sender.SmokeSendEmailProbes) != 2 || sender.SmokeSendEmailProbes[0].Count != 4 {
		t.Fatalf("sender config: %v %+v", err, sender.SmokeSendEmailProbes)
	}
	_, err = LoadSmokePingSenderConfig(dir, path, nil, "agent2")
	if err == nil || !strings.Contains(err.Error(), "no assigned targets") {
		t.Fatalf("unassigned sender: %v", err)
	}
	if len(cfg.SmokeSendEmailProbes) != 2 {
		t.Fatal("missing probe")
	}
	instrumentSmokeRRD(t, &cfg, rrdtool, dir)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, listener, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, successErr := os.Stat(filepath.Join(dir, "data", "site.rrd.updated"))
		_, failureErr := os.Stat(filepath.Join(dir, "data", "failed.rrd.updated"))
		if successErr == nil && failureErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("SendEmail RRD update timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	output, err := exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "data", "site.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(output), "U 0 ") {
		t.Fatalf("SendEmail RRD update: %s (%v)", output, err)
	}
	output, err = exec.Command(rrdtool, "lastupdate", filepath.Join(dir, "data", "failed.rrd")).CombinedOutput()
	if err != nil || !strings.Contains(string(output), "U 4 U U U U") {
		t.Fatalf("failed SendEmail RRD update: %s (%v)", output, err)
	}
	client := &http.Client{Timeout: time.Second}
	query := url.Values{"source": {cfg.SmokeSendEmailProbes[0].Name + ".targets"}}
	response, err := client.Get("http://" + listener.Addr().String() + "/targets?" + query.Encode())
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), "127.0.0.1") {
		t.Fatalf("dashboard target: %d %s %v", response.StatusCode, body, err)
	}
	checkSmokeHistoryEndpoints(t, listener, cfg.SmokeSendEmailProbes[0].Name, "127.0.0.1")
}

func TestSmokePingSendEmailSenderSchedule(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 60
pings = 3
AVERAGE 0.5 1 100
*** Slaves ***
secrets = secrets
+ agent1
display_name = First
color = 112233
*** Probes ***
+ SendEmail
from = a@example.test
to = b@example.test
step = 20
offset = 25%%
*** Targets ***
probe = SendEmail
slaves = agent1
nomasterpoll = yes
pings = 5
+ site
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	master, err := LoadSmokePingConfig(dir, path)
	if err != nil || len(master.SmokeSendEmailProbes) != 0 || len(master.SmokeRRD) != 1 {
		t.Fatalf("master: %v %+v", err, master.SmokeSendEmailProbes)
	}
	sender, err := LoadSmokePingSenderConfig(dir, path, nil, "agent1")
	if err != nil || len(sender.SmokeSendEmailProbes) != 1 {
		t.Fatalf("sender: %v", err)
	}
	p := sender.SmokeSendEmailProbes[0]
	if p.Count != 5 || p.Port != 25 || p.Interval != 20*time.Second || sender.SmokeSchedules[p.Name].Offset != 5*time.Second {
		t.Fatalf("sender probe: %+v schedule: %+v", p, sender.SmokeSchedules[p.Name])
	}
}
