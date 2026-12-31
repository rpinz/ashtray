package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-zeromq/zmq4"

	"github.com/rpinz/ashtray/internal/message"
)

func TestDistributedReconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	reservation, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "tcp://" + reservation.Addr().String()
	if err := reservation.Close(); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := DashboardConfig{Limit: 5, Receivers: []ReceiverConfig{{
		Name: "receiver", DataID: "combined", Type: "fping", Endpoint: endpoint,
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
	time.Sleep(100 * time.Millisecond)
	publish := func(latency float64) {
		t.Helper()
		pub := zmq4.NewPub(ctx)
		if err := pub.Listen(endpoint); err != nil {
			t.Fatal(err)
		}
		defer pub.Close()
		data, err := json.Marshal(message.Message{Type: "fping", Source: "original", TS: latency, Data: []map[string]any{
			{"host": "example.com", "avg": latency, "min": latency, "max": latency, "loss": 0.0},
		}})
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Timeout: time.Second}
		for {
			if err := pub.Send(zmq4.NewMsg(data)); err != nil {
				t.Fatal(err)
			}
			resp, err := client.Get("http://" + listener.Addr().String() + "/fragments/live")
			if err == nil {
				body, readErr := io.ReadAll(resp.Body)
				resp.Body.Close()
				if readErr != nil {
					t.Fatal(readErr)
				}
				if strings.Contains(string(body), fmt.Sprintf("%.2f ms", latency)) {
					return
				}
			}
			select {
			case <-ctx.Done():
				t.Fatalf("dashboard did not reconnect: %v", ctx.Err())
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	publish(2)
	time.Sleep(100 * time.Millisecond)
	publish(9)
}
