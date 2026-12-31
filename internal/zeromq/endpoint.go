package zeromq

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/go-zeromq/zmq4"
)

// ValidateEndpoint validates a ZeroMQ endpoint before starting retry loops.
func ValidateEndpoint(endpoint string) error {
	transport, address, ok := strings.Cut(endpoint, "://")
	if !ok || address == "" {
		return fmt.Errorf("invalid ZeroMQ endpoint %q", endpoint)
	}
	supported := false
	for _, name := range zmq4.Transports() {
		if transport == name {
			supported = true
			break
		}
	}
	if !supported {
		return fmt.Errorf("unsupported ZeroMQ transport %q", transport)
	}
	if transport == "tcp" {
		host, port, err := net.SplitHostPort(address)
		if err != nil || host == "" {
			return fmt.Errorf("invalid ZeroMQ TCP endpoint %q", endpoint)
		}
		n, err := strconv.Atoi(port)
		if err != nil || n <= 0 || n > 65535 {
			return fmt.Errorf("invalid ZeroMQ TCP port in %q", endpoint)
		}
	}
	return nil
}
