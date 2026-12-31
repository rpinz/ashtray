package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingAnotherSSHBootstrap(t *testing.T) {
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go func() {
		for {
			conn, err := server.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			_, _ = conn.Write([]byte("SSH-2.0-test\r\n"))
			buf := make([]byte, 1024)
			_, _ = conn.Read(buf)
			conn.Close()
		}
	}()
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ AnotherSSH
*** Targets ***
probe = AnotherSSH
slaves = agent1
port = %d
mininterval = 0
timeout = 2
interval = established
greeting = SSH-bootstrap-test
+ first
host = 127.0.0.1
+ second
host = 127.0.0.1
pings = 4
`, filepath.Join(dir, "data"), server.Addr().(*net.TCPAddr).Port)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	receiver, err := LoadSmokePingConfig(dir, path)
	if err != nil {
		t.Fatal(err)
	}
	assignments := []smokeping.SenderAssignment{
		{Path: "first", Pings: 3, Config: receiver.SmokeSenderConfigs[smokeSourceID("first")]},
		{Path: "second", Pings: 4, Config: receiver.SmokeSenderConfigs[smokeSourceID("second")]},
	}
	cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeAnotherSSHProbes) != 2 || cfg.SmokeAnotherSSHProbes[0].Options.Greeting != "SSH-bootstrap-test" ||
		cfg.SmokeAnotherSSHProbes[0].Options.Timeout != 2*time.Second || cfg.SmokeAnotherSSHProbes[1].Count != 4 {
		t.Fatalf("unexpected AnotherSSH bootstrap: %+v", cfg.SmokeAnotherSSHProbes)
	}
	for _, probe := range cfg.SmokeAnotherSSHProbes {
		msg, err := probe.Once(context.Background())
		if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
			t.Fatalf("AnotherSSH result: %+v (%v)", msg, err)
		}
	}
	for _, change := range []func(*smokeping.AnotherSSHOptions){
		func(c *smokeping.AnotherSSHOptions) { c.Greeting = "valid\nbinary = /bin/sh" },
		func(c *smokeping.AnotherSSHOptions) { c.Interval = "invalid" },
		func(c *smokeping.AnotherSSHOptions) { c.Timeout = 500 * time.Millisecond },
		func(c *smokeping.AnotherSSHOptions) { c.Port = 0 },
	} {
		assignment := assignments[0]
		settings := *assignment.Config
		options := *settings.AnotherSSH
		settings.AnotherSSH = &options
		assignment.Config = &settings
		change(&options)
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
			t.Errorf("accepted invalid AnotherSSH settings %+v", options)
		}
	}
}
