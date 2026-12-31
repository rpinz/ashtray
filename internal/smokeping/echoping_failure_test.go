package smokeping

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEchoPingLossAndExcessReplies(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "echoping")
	p := EchoPingProbe{Name: "echo", Host: "localhost", Command: binary, Count: 1, Interval: time.Second, Options: EchoPingOptions{Timeout: "5"}}
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	msg, err := p.Once(context.Background())
	if err != nil || msg.Data[0]["loss"] != float64(1) {
		t.Fatalf("missing output should produce loss: %#v %v", msg, err)
	}
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf 'Elapsed time: 0.1 seconds\\nElapsed time: 0.2 seconds\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Once(context.Background()); err == nil || !strings.Contains(err.Error(), "more results") {
		t.Fatalf("excess results accepted: %v", err)
	}
}
