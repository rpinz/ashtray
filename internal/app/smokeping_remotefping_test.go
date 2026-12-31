package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestRemoteFPingExecution(t *testing.T) {
	dir := t.TempDir()
	command, argsPath := filepath.Join(dir, "remote-shell"), filepath.Join(dir, "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$REMOTE_ARGS\"\nprintf 'localhost : 99 1 - 4\\n' >&2\nexit 1\n"
	if err := os.WriteFile(command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REMOTE_ARGS", argsPath)
	config := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 10
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ RemoteFPing
binary = %s
rbinary = /usr/bin/fping
rhost = probe.example.net
ruser = operator
rport = 2222
blazemode = true
timeout = 1.5
*** Targets ***
probe = RemoteFPing
+ remote
host = localhost
`, filepath.Join(dir, "data"), command)
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSmokePingConfig(dir, path)
	if err != nil || len(cfg.Probes) != 1 {
		t.Fatalf("config: %+v (%v)", cfg.Probes, err)
	}
	assigned, err := LoadSmokePingSenderAssignments(dir, path, "agent1",
		[]smokeping.SenderAssignment{{Path: "remote", Pings: 3}})
	if err != nil || len(assigned.Probes) != 1 || !reflect.DeepEqual(assigned.Probes[0].CommandArgs, cfg.Probes[0].CommandArgs) {
		t.Fatalf("automatic RemoteFPing assignment: %+v (%v)", assigned.Probes, err)
	}
	msg, err := cfg.Probes[0].Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if msg.Data[0]["median"] != 4.0 || msg.Data[0]["loss"] != 1.0/3 {
		t.Fatalf("remote result: %+v", msg.Data)
	}
	raw, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte("-loperator\n-p2222\nprobe.example.net\n/usr/bin/fping\n-C\n4\n-q\n-B1\n-r1\n-t1500\n-i10\nlocalhost\n")
	if !reflect.DeepEqual(raw, want) {
		t.Fatalf("remote shell arguments:\n%s", raw)
	}
	if perl, err := exec.LookPath("perl"); err == nil && smokePingAvailable(t) {
		const oracle = `
use strict;
use warnings;
open my $fh, '<', $ARGV[0] or die $!;
my $source = do { local $/; <$fh> };
my ($method) = $source =~ /(sub binary \{.*?\n\})/s or die "missing binary";
{ package OracleBase; sub binary { return "/usr/bin/ssh" } }
eval "package Oracle; our \@ISA = ('OracleBase'); $method"; die $@ if $@;
my $probe = bless {properties => {ruser => 'operator', rport => 2222, rhost => 'probe.example.net', rbinary => '/usr/bin/fping'}}, 'Oracle';
print join("\n", $probe->binary);
`
		oracleArgs, err := exec.Command(perl, "-e", oracle, "../../SmokePing/lib/Smokeping/probes/RemoteFPing.pm").CombinedOutput()
		if err != nil {
			t.Fatalf("Perl RemoteFPing oracle: %s (%v)", oracleArgs, err)
		}
		got := append([]string{"/usr/bin/ssh"}, cfg.Probes[0].CommandArgs...)
		if !reflect.DeepEqual(got, strings.Split(string(oracleArgs), "\n")) {
			t.Fatalf("remote shell arguments %q differ from Perl %q", got, oracleArgs)
		}
	}
	rrdtool := os.Getenv("REAL_RRDTOOL")
	if rrdtool == "" {
		t.Log("set REAL_RRDTOOL to verify persisted output")
		return
	}
	instrumentSmokeRRD(t, &cfg, rrdtool, dir)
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
	rrdPath := filepath.Join(dir, "data", "remote.rrd")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(rrdPath + ".updated"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("remote probe RRD update timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
	raw, err = exec.Command(rrdtool, "lastupdate", rrdPath).CombinedOutput()
	if err != nil || !strings.Contains(string(raw), "U 1 0.004 0.001 0.004 U") {
		t.Fatalf("remote RRD: %s (%v)", raw, err)
	}
}
