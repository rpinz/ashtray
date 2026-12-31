// Package zeromq publishes probe messages using ZeroMQ.
package zeromq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/go-zeromq/zmq4"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
)

// Config selects either a bind or a connect endpoint.
type Config struct {
	Bind    string
	Connect string
}

// Output owns a ZeroMQ PUB socket.
type Output struct {
	socket zmq4.Socket
	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// New starts a PUB socket.
func New(ctx context.Context, cfg Config) (*Output, error) {
	if (cfg.Bind == "") == (cfg.Connect == "") {
		return nil, errors.New("zeromq requires exactly one of bind or connect")
	}
	ctx, cancel := context.WithCancel(ctx)
	socket := zmq4.NewPub(ctx, zmq4.WithAutomaticReconnect(cfg.Connect != ""), zmq4.WithDialerMaxRetries(-1), zmq4.WithDialerRetry(time.Second), zmq4.WithDialerTimeout(2*time.Second))
	var err error
	if cfg.Bind != "" {
		endpoint := strings.Replace(cfg.Bind, "tcp://*:", "tcp://0.0.0.0:", 1)
		err = socket.Listen(endpoint)
	} else {
		err = ValidateEndpoint(cfg.Connect)
	}
	if err != nil {
		cancel()
		_ = socket.Close()
		return nil, fmt.Errorf("zeromq start: %w", err)
	}
	output := &Output{socket: socket, cancel: cancel}
	if cfg.Connect != "" {
		output.done = make(chan struct{})
		go func() {
			defer close(output.done)
			logging.Printf("ashtray.plugins.zeromq", "WARNING", "zeromq: connecting to %s (will retry while unavailable)", cfg.Connect)
			for ctx.Err() == nil {
				err := socket.Dial(cfg.Connect)
				if err == nil {
					return
				}
				if ctx.Err() != nil {
					return
				}
				logging.Printf("ashtray.plugins.zeromq", "WARNING", "zeromq connect %s: %v", cfg.Connect, err)
				timer := time.NewTimer(time.Second)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}()
	}
	return output, nil
}

// Emit sends a single JSON frame compatible with send_json.
func (o *Output) Emit(msg message.Message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("zeromq encode: %w", err)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.socket.Send(zmq4.NewMsg(data)); err != nil {
		return fmt.Errorf("zeromq send: %w", err)
	}
	return nil
}

// Close closes the socket.
func (o *Output) Close() error {
	o.cancel()
	if o.done != nil {
		<-o.done
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	err := o.socket.Close()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
