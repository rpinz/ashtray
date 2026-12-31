package zeromq

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/go-zeromq/zmq4"

	"github.com/rpinz/ashtray/internal/message"
)

func TestConnectBeforePeerAndReconnect(t *testing.T) {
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
	output, err := New(ctx, Config{Connect: endpoint})
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	time.Sleep(100 * time.Millisecond)
	receive := func(source string) {
		t.Helper()
		sub := zmq4.NewSub(ctx)
		defer sub.Close()
		if err := sub.SetOption(zmq4.OptionSubscribe, ""); err != nil {
			t.Fatal(err)
		}
		if err := sub.Listen(endpoint); err != nil {
			t.Fatal(err)
		}
		result := make(chan zmq4.Msg, 1)
		go func() {
			msg, _ := sub.Recv()
			result <- msg
		}()
		for {
			if err := output.Emit(message.Message{Type: "fping", Source: source, TS: 42, Data: []map[string]any{{"host": "host", "loss": 1.0}}}); err != nil {
				t.Fatal(err)
			}
			select {
			case msg := <-result:
				var got message.Message
				if err := json.Unmarshal(msg.Bytes(), &got); err != nil || got.Source != source {
					t.Fatalf("unexpected message %#v: %v", msg, err)
				}
				return
			case <-time.After(50 * time.Millisecond):
			case <-ctx.Done():
				t.Fatalf("publisher did not connect: %v", ctx.Err())
			}
		}
	}
	receive("first")
	time.Sleep(200 * time.Millisecond)
	receive("second")
}
