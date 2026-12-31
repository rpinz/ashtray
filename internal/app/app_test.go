package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gowhisper "github.com/go-graphite/go-whisper"
	"github.com/go-zeromq/zmq4"

	"github.com/rpinz/ashtray/internal/interval"
	"github.com/rpinz/ashtray/internal/message"
)

func TestLoadExample(t *testing.T) {
	cfg, err := LoadConfig("../../examples/standalone_dns")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Bind != "0.0.0.0:7021" || cfg.Limit != 500 || len(cfg.Probes) != 1 || len(cfg.Probes[0].Hosts) != 3 {
		t.Fatalf("unexpected config: %#v", cfg)
	}
	if cfg.Probes[0].Count != 10 || cfg.Probes[0].Interval != 3*time.Second {
		t.Fatalf("unexpected probe: %#v", cfg.Probes[0])
	}
	if cfg.PIDFile != filepath.Join(cfg.RuntimeDir, "ashtray.pid") {
		t.Fatalf("unexpected default pidfile %q", cfg.PIDFile)
	}
	if len(cfg.Targets) != 3 || cfg.Targets[0].Name != "Google" || cfg.Targets[0].Color != "red" || cfg.Targets[0].Groups[0] != "public_dns" {
		t.Fatalf("unexpected targets: %#v", cfg.Targets)
	}
	if len(cfg.Warnings) == 0 {
		t.Fatal("expected warnings for unsupported configuration")
	}
	if cfg.Logging == nil {
		t.Fatal("example logging configuration was not recognized")
	}
}

func TestLoadOutputAndPublisherExamples(t *testing.T) {
	for _, tc := range []struct {
		path   string
		output string
		kind   string
	}{
		{"graphite", "graphite_avg", "graphite"},
		{"rrdtool", "rrd_avg", "rrd"},
		{"whisper", "whisper_avg", "whisper"},
		{"distributed_dns/ashtray", "zmq_vodka", "zeromq"},
		{"distributed_shared_graph/ashtray-1", "zmq_vodka", "zeromq"},
		{"distributed_shared_graph/ashtray-2", "zmq_vodka", "zeromq"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			cfg, err := LoadConfig("../../examples/" + tc.path)
			if err != nil {
				t.Fatal(err)
			}
			if len(cfg.Probes) != 1 || len(cfg.ProbeOutputs[cfg.Probes[0].Name]) != 1 || cfg.ProbeOutputs[cfg.Probes[0].Name][0] != tc.output {
				t.Fatalf("unexpected probe routing: %#v", cfg.ProbeOutputs)
			}
			for _, warning := range cfg.Warnings {
				if strings.Contains(warning, `option "protocole"`) {
					t.Fatalf("obsolete Graphite option: %s", warning)
				}
			}
			switch tc.kind {
			case "graphite":
				if _, ok := cfg.Graphite[tc.output]; !ok {
					t.Fatal("missing Graphite output")
				}
			case "rrd":
				if _, ok := cfg.RRD[tc.output]; !ok {
					t.Fatal("missing RRD output")
				}
			case "whisper":
				if _, ok := cfg.Whisper[tc.output]; !ok {
					t.Fatal("missing Whisper output")
				}
			case "zeromq":
				if _, ok := cfg.ZeroMQ[tc.output]; !ok {
					t.Fatal("missing ZeroMQ output")
				}
			}
		})
	}
}

func TestLoadMTRExample(t *testing.T) {
	cfg, err := LoadConfig("../../examples/mtr")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.MTRProbes) != 1 || cfg.MTRProbes[0].Target != "1.1.1.1" || cfg.MTRProbes[0].Interval != 3*time.Second {
		t.Fatalf("unexpected MTR config: %#v", cfg.MTRProbes)
	}
	if len(cfg.GroupPlots) != 1 || cfg.GroupPlots[0].Kind != "mtr" {
		t.Fatalf("MTR graph not configured: %#v", cfg.GroupPlots)
	}
}

func TestUnsupportedLoggingConfigurationWarns(t *testing.T) {
	dir := t.TempDir()
	config := `probes:
  - {name: ping, type: fping, output: [metrics], groups: [{name: hosts, hosts: [localhost]}]}
plugins:
  - {name: metrics, type: prometheus, port: 0}
logging:
  version: 1
  handlers:
    file: {class: logging.handlers.RotatingFileHandler}
`
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Logging != nil || !strings.Contains(strings.Join(cfg.Warnings, "\n"), "unsupported logging configuration") {
		t.Fatalf("unsupported logging must warn and fall back: %#v", cfg.Warnings)
	}
}

func TestForegroundMTRDashboard(t *testing.T) {
	dir := t.TempDir()
	trace, ping := filepath.Join(dir, "traceroute"), filepath.Join(dir, "fping")
	for path, script := range map[string]string{
		trace: "#!/bin/sh\nprintf 'header\\n1 10.0.0.1\\n2 10.0.0.2\\n'\n",
		ping:  "#!/bin/sh\nprintf '10.0.0.1 : 2 4\\n10.0.0.2 : - -\\n' >&2\nexit 1\n",
	} {
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	config := fmt.Sprintf(`probes:
  - name: route
    type: standard
    host: destination
    group: route.test
    default_graph: mtr
    output: [vodka]
plugins:
  - name: standard
    type: fping_mtr
    command: %q
    traceroute: %q
    interval: 1s
  - name: vodka
    type: vodka
    apps: {graphsrv: {graphs: {mtr: {type: mtr, id_field: host}}}}
`, ping, trace)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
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
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get("http://" + listener.Addr().String() + "/fragments/live")
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				t.Fatal(readErr)
			}
			overview, overviewErr := client.Get("http://" + listener.Addr().String() + "/fragments/targets")
			if overviewErr != nil {
				t.Fatal(overviewErr)
			}
			graph, graphErr := io.ReadAll(overview.Body)
			overview.Body.Close()
			if graphErr != nil {
				t.Fatal(graphErr)
			}
			if strings.Contains(string(body), "destination / hop 1: 10.0.0.1") &&
				strings.Contains(string(body), "3.00 ms") && strings.Contains(string(body), "100.0%") &&
				strings.Contains(string(graph), "MTR destination") && strings.Contains(string(graph), "mtr-loss") {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("dashboard did not display MTR results: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestIntervals(t *testing.T) {
	for _, tt := range []struct {
		value string
		want  time.Duration
	}{
		{"500ms", 500 * time.Millisecond},
		{"0s", 0},
		{"1m30.5s", 90*time.Second + 500*time.Millisecond},
		{"1d1s", 24*time.Hour + time.Second},
	} {
		got, err := interval.Parse(tt.value)
		if err != nil || got != tt.want {
			t.Errorf("%s: got %v, %v; want %v", tt.value, got, err, tt.want)
		}
	}
	for _, value := range []string{"", "1x", "1s junk", "1"} {
		if _, err := interval.Parse(value); err == nil {
			t.Errorf("%q should fail", value)
		}
	}
}

func TestConfigRejectsUnsupportedOutput(t *testing.T) {
	dir := t.TempDir()
	data := `probes:
  - name: latency
    type: fping
    output: [unknown]
    groups:
      - name: test
        hosts: [example.com]
plugins:
  - name: unknown
    type: unknown
`
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(dir); err == nil || !strings.Contains(err.Error(), "unsupported output") {
		t.Fatalf("expected unsupported output error, got %v", err)
	}
}

func TestForegroundZeroMQ(t *testing.T) {
	dir := t.TempDir()
	command := filepath.Join(dir, "fping")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'example.com : 5 10 15\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "tcp://" + reservation.Addr().String()
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`probes:
  - name: latency
    type: std_fping
    output: [remote]
    groups:
      - name: dns
        hosts: [example.com]
plugins:
  - name: std_fping
    type: fping
    command: %q
    interval: 100ms
  - name: remote
    type: zeromq
    bind: %q
`, command, endpoint)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan error, 1)
	go func() { done <- Run(ctx, nil, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	subscriber := zmq4.NewSub(ctx)
	defer subscriber.Close()
	if err := subscriber.SetOption(zmq4.OptionSubscribe, ""); err != nil {
		t.Fatal(err)
	}
	if err := subscriber.Dial(endpoint); err != nil {
		t.Fatal(err)
	}
	frame, err := subscriber.Recv()
	if err != nil {
		t.Fatal(err)
	}
	var msg message.Message
	if err := json.Unmarshal(frame.Bytes(), &msg); err != nil || msg.Source != "latency" || len(msg.Data) != 1 {
		t.Fatalf("unexpected message: %#v: %v", msg, err)
	}
}

func TestForegroundCommandZeroMQ(t *testing.T) {
	dir := t.TempDir()
	command := filepath.Join(dir, "command")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'host: %s\\nvalue: 42\\n' \"$1\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "tcp://" + reservation.Addr().String()
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`probes:
  - name: custom
    type: command
    command: '%s {host}'
    interval: 100ms
    output: [remote]
    groups:
      - name: targets
        hosts: [example.com]
plugins:
  - name: remote
    type: zeromq
    bind: %q
`, command, endpoint)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan error, 1)
	go func() { done <- Run(ctx, nil, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	subscriber := zmq4.NewSub(ctx)
	defer subscriber.Close()
	if err := subscriber.SetOption(zmq4.OptionSubscribe, ""); err != nil {
		t.Fatal(err)
	}
	if err := subscriber.Dial(endpoint); err != nil {
		t.Fatal(err)
	}
	frame, err := subscriber.Recv()
	if err != nil {
		t.Fatal(err)
	}
	var msg message.Message
	if err := json.Unmarshal(frame.Bytes(), &msg); err != nil || msg.Type != "command" || msg.Source != "custom" || len(msg.Data) != 1 || msg.Data[0]["value"] != 42.0 {
		t.Fatalf("unexpected command message: %#v: %v", msg, err)
	}
}

func TestForegroundCommandPrometheus(t *testing.T) {
	dir := t.TempDir()
	command := filepath.Join(dir, "command")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'host: %s\\nmin: 1\\navg: 2\\nmax: 3\\ncnt: 5\\nloss: 0.2\\n' \"$1\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address, port := reservation.Addr().String(), reservation.Addr().(*net.TCPAddr).Port
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`probes:
  - name: custom
    type: command
    command: '%s {host}'
    interval: 1s
    output: [metrics]
    groups:
      - name: targets
        hosts: [example.com]
plugins:
  - name: metrics
    type: prometheus
    port: %d
`, command, port)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, nil, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get("http://" + address + "/metrics")
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if strings.Contains(string(body), `packet_loss{host="example.com"} 20`) &&
				strings.Contains(string(body), `number_of_packets_sent_total{host="example.com"} 5`) {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("command metrics did not appear: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestForegroundGraphite(t *testing.T) {
	dir := t.TempDir()
	command := filepath.Join(dir, "fping")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf '8.8.8.8 : 10 - 20\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	carbon, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer carbon.Close()
	config := fmt.Sprintf(`probes:
  - name: latency
    type: std_fping
    output: [graphite_avg]
    groups:
      - name: dns
        hosts: [8.8.8.8]
plugins:
  - name: std_fping
    type: fping
    command: %q
    interval: 1s
  - name: graphite_avg
    type: graphite
    graphite_host: 127.0.0.1
    port: %d
    filename: "{source}-{host}-{field}"
    field: avg
`, command, carbon.Addr().(*net.TCPAddr).Port)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, nil, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	if err := carbon.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := carbon.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "ashtray.latency.8_8_8_8.avg 15 ") {
		t.Fatalf("unexpected Carbon message %q: %v", line, err)
	}
}

func TestForegroundRRD(t *testing.T) {
	dir := t.TempDir()
	fping := filepath.Join(dir, "fping")
	rrdtool := filepath.Join(dir, "rrdtool")
	if err := os.WriteFile(fping, []byte("#!/bin/sh\nprintf 'example.com : 5 10 15\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncase \"$1\" in\ncreate) : > \"$2\" ;;\nupdate) printf '%s\\n' \"$3\" >> \"$2.updates\" ;;\nfetch) printf 'latency\\n\\n100: 1.5\\n110: 2.5\\n' ;;\nesac\n"
	if err := os.WriteFile(rrdtool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`probes:
  - name: latency
    type: std_fping
    output: [vodka, rrd_avg]
    groups:
      - name: dns
        hosts: [example.com]
plugins:
  - name: std_fping
    type: fping
    command: %q
    interval: 1s
  - name: rrd_avg
    type: rrd
    command: %q
    filename: "{source}-{host}-{field}.rrd"
    field: avg
    step: 3
    data_sources: ["DS:latency:GAUGE:4:0:U"]
    archives: ["RRA:AVERAGE:0.5:1:1000"]
  - {name: vodka, type: vodka}
`, fping, rrdtool)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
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
		data, err := os.ReadFile(filepath.Join(dir, "latency-example.com-avg.rrd.updates"))
		if err == nil && strings.Contains(string(data), ":10.0000") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("RRD update was not written: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	client := &http.Client{Timeout: time.Second}
	resp, err := client.Get("http://" + listener.Addr().String() + "/history?source=latency&host=example.com&field=avg")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<polyline") {
		t.Fatalf("unexpected RRD runtime history: %d %s (%v)", resp.StatusCode, body, err)
	}
}

func TestForegroundLogparseDashboard(t *testing.T) {
	dir := t.TempDir()
	logfile := filepath.Join(dir, "geth.log")
	if err := os.WriteFile(logfile, []byte("blocks=10 elapsed=2s\nblocks=20 elapsed=3s\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config := `probes:
  - name: geth
    type: logparse
    output: [vodka]
    path: geth.log
    group: geth.test
    group_field: path
    default_graph: throughput
    backlog: 100
    aggregate: {count: 2}
    fields:
      blocks: {type: int, parser: 'blocks=(\d+)', aggregate: sum}
      elapsed: {type: float, parser: 'elapsed=([\d\.]+)s', aggregate: sum}
      bps: {type: float, eval: '{blocks}/{elapsed}', aggregate: eval}
plugins:
  - name: vodka
    type: vodka
    apps:
      graphsrv:
        graphs:
          throughput: {type: multitarget, plot_y: bps}
    data:
      - type: logparse
        handlers:
          - type: index
            index: path
          - type: store
            container: list
            limit: 500
`
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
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
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get("http://" + listener.Addr().String() + "/fragments/live")
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if strings.Contains(string(body), "geth.log") && strings.Contains(string(body), ">6</strong> bps") {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("dashboard did not display log metrics: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	resp, err := client.Get("http://" + listener.Addr().String() + "/group?source=geth&group=test")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "geth.log / bps") ||
		strings.Contains(string(body), "geth.log / blocks") {
		t.Fatalf("unexpected configured graph %d %s: %v", resp.StatusCode, body, err)
	}
}

func TestForegroundStringLogparse(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "log"), []byte("state=ready flag=False\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config := `probes:
  - name: log
    type: logparse
    path: log
    backlog: 100
    output: [vodka]
    group: log.g
    group_field: path
    fields:
      state: {type: str, parser: 'state=(\w+)'}
      flag: {type: bool, parser: 'flag=(\w+)'}
plugins:
  - {name: vodka, type: vodka}
`
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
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
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get("http://" + listener.Addr().String() + "/graph_data?source=log.g&targets=all")
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if strings.Contains(string(body), `"state":"ready"`) && strings.Contains(string(body), `"flag":true`) {
				index, err := client.Get("http://" + listener.Addr().String() + "/fragments/targets")
				if err != nil {
					t.Fatal(err)
				}
				content, err := io.ReadAll(index.Body)
				index.Body.Close()
				if err != nil || !strings.Contains(string(content), "<strong>state</strong>: ready") ||
					!strings.Contains(string(content), "<strong>flag</strong>: true") {
					t.Fatalf("dashboard missing text or boolean value: %s (%v)", content, err)
				}
				return
			}
		}
		select {
		case err := <-done:
			done <- err
			t.Fatalf("runtime exited before serving log data: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("dashboard did not serve string log record: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestForegroundWhisper(t *testing.T) {
	dir := t.TempDir()
	command := filepath.Join(dir, "fping")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'example.com : 5 10 15\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`probes:
  - name: latency
    type: std_fping
    output: [whisper_avg]
    groups:
      - name: dns
        hosts: [example.com]
plugins:
  - name: std_fping
    type: fping
    command: %q
    interval: 1s
  - name: whisper_avg
    type: whisper
    filename: "{source}-{host}-{field}.wsp"
    field: avg
    retention: ["1s:1d"]
`, command)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, nil, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	filename := filepath.Join(dir, "latency-example.com-avg.wsp")
	for {
		db, err := gowhisper.Open(filename)
		if err == nil {
			now := time.Now().Unix()
			series, fetchErr := db.Fetch(int(now-5), int(now+1))
			_ = db.Close()
			if fetchErr == nil {
				for _, value := range series.Values() {
					if value == 10 {
						return
					}
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("Whisper value was not written: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestForegroundDashboard(t *testing.T) {
	dir := t.TempDir()
	promPort, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	promAddress := promPort.Addr().String()
	promNumber := promPort.Addr().(*net.TCPAddr).Port
	if err := promPort.Close(); err != nil {
		t.Fatal(err)
	}
	command := filepath.Join(dir, "fping")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf 'example.com : 5 10 15\\n' >&2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`probes:
  - name: latency
    type: std_fping
    output: [vodka, metrics]
    groups:
      - name: dns
        hosts: [example.com]
plugins:
  - name: std_fping
    type: fping
    command: %q
    interval: 1s
  - name: vodka
    type: vodka
  - name: metrics
    type: prometheus
    port: %d
`, command, promNumber)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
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
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := client.Get("http://" + listener.Addr().String() + "/fragments/live")
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if strings.Contains(string(body), "example.com") && strings.Contains(string(body), "10.00 ms") {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("dashboard did not display probe results: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	for {
		resp, err := client.Get("http://" + promAddress + "/metrics")
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if strings.Contains(string(body), `number_of_packets_sent_total{host="example.com"}`) {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("metrics did not display probe results: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
