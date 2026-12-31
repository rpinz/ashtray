package rrd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"golang.org/x/sys/unix"
)

func TestRealRRDReaderLockRetry(t *testing.T) {
	command := os.Getenv("REAL_RRDTOOL")
	if command == "" {
		t.Skip("set REAL_RRDTOOL to an rrdtool executable")
	}
	dir := t.TempDir()
	path, wrapper, calls := filepath.Join(dir, "host.rrd"), filepath.Join(dir, "rrdtool"), filepath.Join(dir, "calls")
	now := time.Now().Unix()
	args := []string{"create", path, "--start", strconv.FormatInt(now-20, 10), "--step", "10",
		"DS:uptime:GAUGE:20:0:U", "DS:loss:GAUGE:20:0:1", "DS:median:GAUGE:20:0:U",
		"DS:ping1:GAUGE:20:0:U", "RRA:AVERAGE:0.5:1:100"}
	if data, err := exec.Command(command, args...).CombinedOutput(); err != nil {
		t.Fatalf("create RRD: %s (%v)", data, err)
	}
	t.Setenv("RRD_REAL_COMMAND", command)
	t.Setenv("RRD_REAL_CALLS", calls)
	script := "#!/bin/sh\nif [ \"$1\" = update ]; then echo update >> \"$RRD_REAL_CALLS\"; fi\nexec \"$RRD_REAL_COMMAND\" \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	output, err := NewSmoke(ctx, SmokeConfig{Command: wrapper, Filename: path, Step: 10, Pings: 1, Archives: []string{"RRA:AVERAGE:0.5:1:100"}})
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	lock := unix.Flock_t{Type: unix.F_RDLCK, Whence: 0}
	if err := unix.FcntlFlock(file.Fd(), unix.F_SETLK, &lock); err != nil {
		t.Fatal(err)
	}
	defer func() {
		lock.Type = unix.F_UNLCK
		_ = unix.FcntlFlock(file.Fd(), unix.F_SETLK, &lock)
	}()
	done := make(chan error, 1)
	finished := false
	defer func() {
		cancel()
		if !finished {
			<-done
		}
	}()
	go func() {
		done <- output.Emit(message.Message{Type: "fping", Source: "ping", TS: float64(now - 10),
			Data: []map[string]any{{"host": "host", "cnt": 1, "loss": 0.0, "data": []float64{2}}}})
	}()
	deadline := time.Now().Add(900 * time.Millisecond)
	for {
		data, _ := os.ReadFile(calls)
		if strings.Count(string(data), "\n") >= 2 {
			break
		}
		select {
		case err := <-done:
			finished = true
			t.Fatalf("update stopped before lock release: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("RRD update did not retry the reader lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	lock.Type = unix.F_UNLCK
	if err := unix.FcntlFlock(file.Fd(), unix.F_SETLK, &lock); err != nil {
		t.Fatal(err)
	}
	err = <-done
	finished = true
	if err != nil {
		t.Fatalf("update after lock release: %v", err)
	}
	data, err := exec.Command(command, "lastupdate", path).CombinedOutput()
	if err != nil || !strings.Contains(string(data), "U 0 0.002 0.002") {
		t.Fatalf("missing persisted update: %s (%v)", data, err)
	}
}
