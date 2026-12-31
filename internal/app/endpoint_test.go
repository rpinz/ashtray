package app

import (
	"testing"

	"github.com/rpinz/ashtray/internal/zeromq"
)

func TestReceiverEndpointValidation(t *testing.T) {
	for _, endpoint := range []string{"tcp://127.0.0.1:6021", "tcp://[::1]:6021"} {
		if err := zeromq.ValidateEndpoint(endpoint); err != nil {
			t.Errorf("%s: %v", endpoint, err)
		}
	}
	for _, endpoint := range []string{"invalid", "unknown://somewhere", "tcp://127.0.0.1", "tcp://:123", "tcp://host:0", "tcp://host:65536"} {
		if err := zeromq.ValidateEndpoint(endpoint); err == nil {
			t.Errorf("accepted invalid endpoint %q", endpoint)
		}
	}
}
