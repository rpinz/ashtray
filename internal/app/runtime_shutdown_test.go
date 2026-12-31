package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestShutdownHTTPServerReportsActiveHandlers(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(entered)
		<-release
	}))
	defer server.Close()
	done := make(chan struct{})
	go func() {
		resp, _ := http.Get(server.URL)
		if resp != nil {
			resp.Body.Close()
		}
		close(done)
	}()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := shutdownHTTPServer(ctx, server.Config)
	close(release)
	<-done
	if !errors.Is(err, ErrShutdownIncomplete) {
		t.Fatalf("shutdown error = %v", err)
	}
}
