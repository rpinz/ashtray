package smokeping

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAnotherSSHConfig(t *testing.T) {
	config := `*** General ***
datadir = /tmp/data
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ AnotherSSH
*** Targets ***
probe = AnotherSSH
port = 2222
timeout = 3
mininterval = 0.01
greeting = SSH-check
interval = connect
+ site
host = localhost
`
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	opts := cfg.Targets[0].AnotherSSH
	if opts.Port != 2222 || opts.Timeout != 3*time.Second || opts.MinInterval != 10*time.Millisecond ||
		opts.Greeting != "SSH-check" || opts.Interval != "connect" {
		t.Fatalf("incorrect inherited AnotherSSH options: %+v", opts)
	}
	withoutMinInterval := strings.Replace(config, "mininterval = 0.01\n", "", 1)
	cfg, err = Parse(strings.NewReader(withoutMinInterval))
	if err != nil || cfg.Targets[0].AnotherSSH.Greeting != "SSH-check" || cfg.Targets[0].AnotherSSH.Interval != "connect" {
		t.Fatalf("SSH options lost without mininterval: %+v %v", cfg.Targets, err)
	}
	for _, invalid := range []string{"port = 0", "interval = other", "timeout = 0", "require_noerror = 1"} {
		var input string
		switch {
		case strings.HasPrefix(invalid, "port"):
			input = strings.Replace(config, "port = 2222", invalid, 1)
		case strings.HasPrefix(invalid, "interval"):
			input = strings.Replace(config, "interval = connect", invalid, 1)
		case strings.HasPrefix(invalid, "timeout"):
			input = strings.Replace(config, "timeout = 3", invalid, 1)
		default:
			input = strings.Replace(config, "+ site", invalid+"\n+ site", 1)
		}
		if _, err := Parse(strings.NewReader(input)); err == nil {
			t.Errorf("accepted unsupported option %q", invalid)
		}
	}
}

func sshTestServer(t *testing.T, banner string, delay time.Duration) int {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(time.Second))
				_, _ = io.WriteString(conn, banner)
				buf := make([]byte, 1024)
				if _, err := conn.Read(buf); err == nil {
					time.Sleep(delay)
				}
			}()
		}
	}()
	t.Cleanup(func() { listener.Close(); wg.Wait() })
	return listener.Addr().(*net.TCPAddr).Port
}

func TestAnotherSSHAgainstPerl(t *testing.T) {
	requireSmokePing(t)
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	const script = `
use strict;
use warnings;
use IO::Select;
my ($source, $port, $interval) = @ARGV;
open my $fh, '<', $source or die $!;
my $text = do { local $/; <$fh> };
my ($method) = $text =~ /(sub pingone \(\$\) \{.*?\n\})\n\nsub probevars/s or die "missing pingone";
{ package Oracle; sub pings { 1 } sub do_debug {} }
eval "package Oracle; use Socket; use Fcntl; use Time::HiRes qw(sleep ualarm gettimeofday tv_interval); $method";
die $@ if $@;
my $obj = bless {}, 'Oracle';
my @times = $obj->pingone({addr=>'127.0.0.1', vars=>{
    mininterval=>0, greeting=>'SSH-test', interval=>$interval, port=>$port, timeout=>1
}});
print @times ? $times[0] : 'U';
`
	for _, interval := range []string{"connect", "established", "complete"} {
		for _, good := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/good=%v", interval, good), func(t *testing.T) {
				banner := "HTTP/1.0\r\n"
				if good {
					banner = "SSH-2.0-test\r\n"
				}
				port := sshTestServer(t, banner, 30*time.Millisecond)
				cmd := exec.Command(perl, "-e", script, "../../SmokePing/lib/Smokeping/probes/AnotherSSH.pm", strconv.Itoa(port), interval)
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("Perl oracle: %v: %s", err, out)
				}
				p := AnotherSSHProbe{Name: "test", Host: "127.0.0.1", Count: 1, Interval: time.Second,
					Options: AnotherSSHOptions{Port: port, Timeout: time.Second, Greeting: "SSH-test", Interval: interval}}
				msg, err := p.Once(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				loss := msg.Data[0]["loss"] == float64(1)
				if loss != (strings.TrimSpace(string(out)) == "U") {
					t.Fatalf("Perl %s Go %v", out, msg.Data[0])
				}
				if !loss {
					median := msg.Data[0]["median"].(float64)
					if (interval == "established" || interval == "complete") && median < 20 {
						t.Fatalf("missing server delay: %v", msg.Data[0])
					}
				}
			})
		}
	}
}

func TestAnotherSSHCancellation(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	p := AnotherSSHProbe{Name: "test", Host: "127.0.0.1", Count: 1, Interval: time.Second,
		Options: AnotherSSHOptions{Port: listener.Addr().(*net.TCPAddr).Port, Timeout: 30 * time.Second, Greeting: "SSH-test", Interval: "connect"}}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = p.Once(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatalf("cancellation failed: %v", err)
	}
}
