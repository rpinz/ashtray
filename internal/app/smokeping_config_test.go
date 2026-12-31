package app

import (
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

func TestSmokePingConfigRuntime(t *testing.T) {
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data{rrd}")
	fping := filepath.Join(dir, "fping")
	script := `#!/bin/sh
if [ "$#" -ne 14 ] || [ "$1" != "-C" ] || [ "$2" != "3" ] || [ "$3" != "-q" ] || [ "$4" != "-B1" ] || [ "$5" != "-r1" ] || [ "$6" != "-b128" ] || [ "$7" != "-t1500" ] || [ "$8" != "-i2" ] || [ "$9" != "-p500" ] || [ "${10}" != "--iface=lo" ] || [ "${11}" != "-S192.0.2.1" ] || [ "${12}" != "-O0x20" ] || [ "${13}" != "-k7" ]; then
  exit 3
fi
printf '%s : 1 4 9\n' "${14}" >&2
`
	if err := os.WriteFile(fping, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	notifier := filepath.Join(dir, "notify")
	events := filepath.Join(dir, "alerts.log")
	if err := os.WriteFile(notifier, []byte("#!/bin/sh\nprintf '%s|%s|%s|%s|%s|%s\\n' \"$@\" >> \"$ALERT_LOG\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALERT_LOG", events)
	sendmail := filepath.Join(dir, "sendmail")
	mail := filepath.Join(dir, "mail.log")
	if err := os.WriteFile(sendmail, []byte("#!/bin/sh\ncat >> \"$ALERT_MAIL\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALERT_MAIL", mail)
	path := filepath.Join(dir, "smokeping.conf")
	config := fmt.Sprintf(`*** General ***
datadir = %s
sendmail = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ FPing
binary = %s
packetsize = 128
timeout = 1.5
mininterval = .002
hostinterval = .5
interface = lo
sourceaddress = 192.0.2.1
tos = 0x20
fwmark = 7
*** Alerts ***
to = |%s,ops@example.net
from = alerts@example.net
edgetrigger = yes
+ latency
type = rtt
pattern = >3
comment = high latency
+ slow
type = matcher
pattern = CheckLatency(l=>3,x=>1)
comment = sustained latency
*** Targets ***
probe = FPing
alerts = latency,slow
+ site1
++ router
host = localhost
menu = Router
+ site2
++ router
host = localhost
`, dataDir, sendmail, fping, notifier)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Probes) != 2 || cfg.Probes[0].Name == cfg.Probes[1].Name ||
		!cfg.Probes[0].SmokeMode || cfg.Targets[0].Name != "site1/router / Router" {
		t.Fatalf("unexpected native config translation: %#v", cfg)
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
	for _, path := range []string{
		filepath.Join(dataDir, "site1", "router.rrd"),
		filepath.Join(dataDir, "site2", "router.rrd"),
	} {
		for {
			if _, err := os.Stat(path + ".updated"); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("native target RRD %q update timed out", path)
			}
			time.Sleep(10 * time.Millisecond)
		}
		data, err := exec.Command(rrdtool, "lastupdate", path).CombinedOutput()
		if err != nil || !strings.Contains(string(data), "U 0 0.004 0.001 0.004 0.009") {
			t.Fatalf("native target RRD %q: %s (%v)", path, data, err)
		}
	}
	for {
		data, err := os.ReadFile(events)
		if err == nil && strings.Contains(string(data), "latency|site1.router|loss: 0%|rtt: 4ms|localhost|1") &&
			strings.Contains(string(data), "latency|site2.router|loss: 0%|rtt: 4ms|localhost|1") &&
			strings.Contains(string(data), "slow|site1.router|loss: 0%|rtt: 4ms|localhost|1") &&
			strings.Contains(string(data), "slow|site2.router|loss: 0%|rtt: 4ms|localhost|1") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("native alerts: %s (%v)", data, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	for {
		data, err := os.ReadFile(mail)
		if err == nil && strings.Contains(string(data), "Subject: [SmokeAlert] latency was raised on site1.router") &&
			strings.Contains(string(data), "Subject: [SmokeAlert] latency was raised on site2.router") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("native alert email: %s (%v)", data, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	client := &http.Client{Timeout: time.Second}
	for {
		response, err := client.Get("http://" + listener.Addr().String() + "/")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err == nil && response.StatusCode == http.StatusOK && strings.Contains(string(body), "site1/router / Router") &&
			strings.Contains(string(body), "site2/router") && strings.Contains(string(body), `aria-label="Target hierarchy"`) &&
			strings.Contains(string(body), `<li style="--target-depth: 0">`) &&
			strings.Contains(string(body), `group=targets">Router</a>`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("native target dashboard: %d %s: %v", response.StatusCode, body, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, probe := range cfg.Probes {
		address := "http://" + listener.Addr().String() + "/history?source=" + url.QueryEscape(probe.Name) + "&host=localhost&field=median"
		response, err := client.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), "History: localhost / median") {
			t.Fatalf("native target history: %d %s: %v", response.StatusCode, body, err)
		}
		address = "http://" + listener.Addr().String() + "/group?source=" + url.QueryEscape(probe.Name) + "&group=targets"
		response, err = client.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		body, err = io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), "History: smoke") ||
			strings.Contains(string(body), "<title>"+probe.Name+" / targets") {
			t.Fatalf("native smoke history button: %d %s: %v", response.StatusCode, body, err)
		}
		address = "http://" + listener.Addr().String() + "/smoke-history?source=" + url.QueryEscape(probe.Name) + "&host=localhost"
		response, err = client.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		body, err = io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK || !strings.Contains(string(body), "Historical smoke latency distribution") {
			t.Fatalf("native smoke history: %d %s: %v", response.StatusCode, body, err)
		}
	}
}
