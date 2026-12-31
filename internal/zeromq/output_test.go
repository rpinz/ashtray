package zeromq

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/go-zeromq/zmq4"
	"github.com/rpinz/ashtray/internal/message"
)

func TestInvalidConfig(t *testing.T) {
	for _, cfg := range []Config{{}, {Bind: "tcp://127.0.0.1:1", Connect: "tcp://127.0.0.1:2"}} {
		if _, err := New(context.Background(), cfg); err == nil {
			t.Fatal("expected invalid configuration error")
		}
	}
}

func TestPythonInteroperability(t *testing.T) {
	python := os.Getenv("PYZMQ_PYTHON")
	if python == "" {
		t.Skip("set PYZMQ_PYTHON to a Python with pyzmq to run interoperability tests")
	}
	for _, mode := range []string{"bind", "connect"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var output *Output
			var endpoint string
			var err error
			if mode == "bind" {
				output, err = New(ctx, Config{Bind: "tcp://127.0.0.1:0"})
				if err != nil {
					t.Fatal(err)
				}
				endpoint = "tcp://" + output.socket.Addr().String()
			} else {
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				endpoint = "tcp://" + listener.Addr().String()
				listener.Close()
			}
			script := `import json, sys, zmq
ctx = zmq.Context()
s = ctx.socket(zmq.SUB)
s.setsockopt(zmq.SUBSCRIBE, b"")
if sys.argv[1] == "bind":
    s.connect(sys.argv[2])
else:
    s.bind(sys.argv[2])
print("READY", flush=True)
if not s.poll(8000):
    raise SystemExit("message timeout")
frames = s.recv_multipart()
print(json.dumps([len(frames), json.loads(frames[0])]), flush=True)
s.close(0)
ctx.term()
`
			cmd := exec.CommandContext(ctx, python, "-u", "-c", script, mode, endpoint)
			cmd.Stderr = os.Stderr
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()
			scanner := bufio.NewScanner(stdout)
			if !scanner.Scan() || scanner.Text() != "READY" {
				t.Fatalf("subscriber failed to start: %v", scanner.Err())
			}
			if mode == "connect" {
				output, err = New(ctx, Config{Connect: endpoint})
				if err != nil {
					t.Fatal(err)
				}
			}
			defer output.Close()
			results := make(chan string, 1)
			go func() {
				if scanner.Scan() {
					results <- scanner.Text()
				} else {
					results <- ""
				}
			}()
			msg := message.Message{Type: "fping", Source: "probe", TS: 42, Data: []map[string]any{{"host": "example.com", "loss": 1.0}}}
			var line string
			for line == "" {
				if err := output.Emit(msg); err != nil {
					t.Fatal(err)
				}
				select {
				case line = <-results:
					if line == "" {
						t.Fatal("subscriber returned no message")
					}
				case <-time.After(30 * time.Millisecond):
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			var frame []json.RawMessage
			if err := json.Unmarshal([]byte(line), &frame); err != nil || len(frame) != 2 || string(frame[0]) != "1" {
				t.Fatalf("expected one JSON frame, got %q: %v", line, err)
			}
			var received message.Message
			if err := json.Unmarshal(frame[1], &received); err != nil || received.Source != msg.Source || received.Type != msg.Type || received.TS != msg.TS {
				t.Fatalf("unexpected message %s: %v", line, err)
			}
			if err := cmd.Wait(); err != nil {
				t.Fatal(fmt.Errorf("subscriber: %w", err))
			}
		})
	}
}

func TestPythonPublisherToGoSubscriberInterop(t *testing.T) {
	python := os.Getenv("PYZMQ_PYTHON")
	if python == "" {
		t.Skip("set PYZMQ_PYTHON to a Python with pyzmq to run interoperability tests")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "tcp://" + listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	script := `import json, sys, time, zmq
ctx = zmq.Context()
s = ctx.socket(zmq.PUB)
s.bind(sys.argv[1])
print("READY", flush=True)
message = {"type": "fping", "source": "python", "ts": 42, "data": [{"host": "example.com", "loss": 1.0}]}
for _ in range(100):
    time.sleep(0.05)
    s.send_json(message)
s.close(0)
ctx.term()
`
	cmd := exec.CommandContext(ctx, python, "-u", "-c", script, endpoint)
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	scanner := bufio.NewScanner(stdout)
	if !scanner.Scan() || scanner.Text() != "READY" {
		t.Fatalf("publisher failed to start: %v", scanner.Err())
	}
	sub := zmq4.NewSub(ctx, zmq4.WithTimeout(7*time.Second))
	defer sub.Close()
	if err := sub.SetOption(zmq4.OptionSubscribe, ""); err != nil {
		t.Fatal(err)
	}
	if err := sub.Dial(endpoint); err != nil {
		t.Fatal(err)
	}
	msg, err := sub.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.Frames) != 1 {
		t.Fatalf("expected one ZeroMQ frame, got %d", len(msg.Frames))
	}
	var received message.Message
	if err := json.Unmarshal(msg.Frames[0], &received); err != nil {
		t.Fatal(err)
	}
	if received.Source != "python" || received.Type != "fping" || received.TS != 42 {
		t.Fatalf("unexpected Python message: %+v", received)
	}
}

func TestInvalidTransport(t *testing.T) {
	_, err := New(context.Background(), Config{Bind: "invalid://endpoint"})
	if err == nil || !strings.Contains(err.Error(), "zeromq start") {
		t.Fatalf("expected bind error, got %v", err)
	}
}
