package app

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/go-zeromq/zmq4"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/web"
)

func TestLoadDistributedExamples(t *testing.T) {
	for _, path := range []string{"../../examples/distributed_dns/vodka", "../../examples/distributed_shared_graph/vodka"} {
		cfg, err := LoadDashboardConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Bind != "0.0.0.0:7021" || cfg.Limit != 500 || len(cfg.Receivers) == 0 || cfg.Receivers[0].DataID != "latency" {
			t.Fatalf("unexpected distributed config %#v", cfg)
		}
		if len(cfg.Targets) < 2 {
			t.Fatalf("missing distributed target metadata: %#v", cfg.Targets)
		}
		if graph, ok := cfg.LegacyGraphs["multitarget"]; !ok || graph.LegacyUnsupported || graph.Field != "avg" {
			t.Fatalf("missing distributed graph definition: %#v", cfg.LegacyGraphs)
		}
		if cfg.Logging == nil {
			t.Fatalf("logging configuration was not recognized for %s", path)
		}
		if len(cfg.Receivers) == 2 && cfg.Receivers[1].DataID != "latency" {
			t.Fatalf("unexpected shared data id: %#v", cfg.Receivers[1])
		}
	}
}

func TestDistributedMessagePreservesIntegers(t *testing.T) {
	raw := `{"type":"logparse","source":"logs","ts":42,"data":[{"path":"/log","value":9007199254740993}]}`
	msg, err := decodeMessage([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if msg.Data[0]["value"] != json.Number("9007199254740993") {
		t.Fatalf("integer lost precision: %#v", msg.Data[0]["value"])
	}
	dashboard, err := web.NewDashboard(2)
	if err != nil {
		t.Fatal(err)
	}
	dashboard.ConfigureTargets([]web.Target{{Source: "logs", Host: "/log", Groups: []string{"service"}}})
	if err := dashboard.Emit(msg); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	dashboard.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/graph_data?source=logs.service&targets=all", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"value":9007199254740993`) {
		t.Fatalf("RPC lost integer precision: %d %s", response.Code, response.Body)
	}
	for _, invalid := range []string{raw + ` {}`, raw + ` garbage`} {
		if _, err := decodeMessage([]byte(invalid)); err == nil {
			t.Errorf("accepted trailing JSON: %q", invalid)
		}
	}
}

func TestDistributedPythonPublisher(t *testing.T) {
	python := os.Getenv("PYZMQ_PYTHON")
	if python == "" {
		t.Skip("set PYZMQ_PYTHON to a Python with pyzmq")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	script := `import json, time, zmq
ctx = zmq.Context()
s = ctx.socket(zmq.PUB)
port = s.bind_to_random_port("tcp://127.0.0.1")
print(port, flush=True)
msg = {"type":"fping", "source":"python", "ts":42, "data":[{"host":"example.com", "loss":1.0}]}
while True:
    s.send_json(msg)
    time.sleep(0.03)
`
	cmd := exec.CommandContext(ctx, python, "-u", "-c", script)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	scanner := bufio.NewScanner(stdout)
	if !scanner.Scan() {
		t.Fatalf("Python publisher failed to start: %v", scanner.Err())
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := DashboardConfig{Limit: 5, Receivers: []ReceiverConfig{{
		Name: "receiver", DataID: "python", Type: "fping", Endpoint: "tcp://127.0.0.1:" + scanner.Text(),
	}}}
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- RunDashboard(runCtx, listener, cfg) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("dashboard: %v", err)
		}
	}()
	client := &http.Client{Timeout: time.Second}
	for {
		resp, err := client.Get("http://" + listener.Addr().String() + "/fragments/live")
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if strings.Contains(string(body), "example.com") && strings.Contains(string(body), "100.0%") {
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("dashboard did not receive Python message: %v", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestDistributedDashboard(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	publisher := zmq4.NewPub(ctx)
	if err := publisher.Listen("tcp://127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}

	defer publisher.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := DashboardConfig{Limit: 5, Targets: []web.Target{{Source: "combined", Host: "example.com", Groups: []string{"dns"}}}, Receivers: []ReceiverConfig{{
		Name: "receiver", DataID: "combined", Type: "fping", Endpoint: "tcp://" + publisher.Addr().String(),
	}}}
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- RunDashboard(runCtx, listener, cfg) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("dashboard: %v", err)
		}
	}()
	raw, err := json.Marshal(message.Message{Type: "fping", Source: "original", TS: 42, Data: []map[string]any{
		{"host": "example.com", "avg": 2.0, "min": 1.0, "max": 3.0, "loss": 0.0, "counter": int64(9007199254740993)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: time.Second}
	for {
		if err := publisher.Send(zmq4.NewMsg(raw)); err != nil {
			t.Fatal(err)
		}
		resp, err := client.Get("http://" + listener.Addr().String() + "/fragments/live")
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if strings.Contains(string(body), "example.com") && strings.Contains(string(body), "combined") && strings.Contains(string(body), "2.00 ms") {
				response, err := client.Get("http://" + listener.Addr().String() + "/graph_data?source=combined.dns&targets=all")
				if err != nil {
					t.Fatal(err)
				}
				rpc, err := io.ReadAll(response.Body)
				response.Body.Close()
				if err != nil || !strings.Contains(string(rpc), `"counter":9007199254740993`) {
					t.Fatalf("distributed RPC integer lost precision: %s (%v)", rpc, err)
				}
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("dashboard did not receive published message: %v", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}
