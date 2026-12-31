package app

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGethExampleRuntime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "geth.log")
	if err := os.WriteFile(path, []byte(strings.Repeat("blocks=5 elapsed=1s\n", 5)), 0600); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile("../../examples/geth/config.yml")
	if err != nil {
		t.Fatal(err)
	}
	configText := strings.Replace(string(config), "path: /home/dev/geth.log", "path: "+path+"\n    backlog: 4096", 1)
	if err := os.WriteFile(filepath.Join(dir, "config.yml"), []byte(configText), 0600); err != nil {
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
		response, err := client.Get("http://" + listener.Addr().String() + "/fragments/targets")
		if err == nil {
			body, readErr := io.ReadAll(response.Body)
			response.Body.Close()
			if readErr != nil {
				t.Fatal(readErr)
			}
			text := string(body)
			if strings.Contains(text, "blocks p/s: 5.00bps") && strings.Contains(text, "blocks: 25") &&
				strings.Contains(text, "elapsed: 5.00s") && strings.Contains(text, "segments: 5") &&
				!strings.Contains(text, "group=test") {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("geth dashboard did not render aggregated data: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
