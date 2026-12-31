package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// ErrShutdownIncomplete indicates HTTP requests may still be using runtime resources.
var ErrShutdownIncomplete = errors.New("HTTP server shutdown incomplete")

func shutdownHTTPServer(ctx context.Context, server *http.Server) error {
	if err := server.Shutdown(ctx); err != nil {
		_ = server.Close()
		return fmt.Errorf("%w: %w", ErrShutdownIncomplete, err)
	}
	return nil
}
