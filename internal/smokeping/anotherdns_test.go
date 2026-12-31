package smokeping

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func TestAnotherDNSConfig(t *testing.T) {
	config := `*** General ***
datadir = /tmp/data
*** Database ***
step = 300
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ AnotherDNS
*** Targets ***
probe = AnotherDNS
lookup = example.test
port = 5353
timeout = 3
mininterval = 0.01
recordtype = AAAA
require_noerror = 1
+ site
host = 127.0.0.1
`
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	opts := cfg.Targets[0].AnotherDNS
	if opts.Lookup != "example.test" || opts.Port != 5353 || opts.Timeout != 3*time.Second ||
		opts.MinInterval != 10*time.Millisecond || opts.RecordType != dnsmessage.TypeAAAA || !opts.RequireNoError {
		t.Fatalf("incorrect inherited AnotherDNS options: %+v", opts)
	}
	for _, invalid := range []string{"protocol = tcp", "port = 0", "recordtype = BAD", "require_nxdomain = 1", "expect_text = anything", "server = example.com"} {
		if _, err := Parse(strings.NewReader(strings.Replace(config, "+ site", invalid+"\n+ site", 1))); err == nil {
			t.Errorf("accepted unsupported option %q", invalid)
		}
	}
	if _, err := Parse(strings.NewReader(strings.Replace(config, "lookup = example.test", "lookup = bad..name", 1))); err == nil {
		t.Fatal("accepted invalid DNS lookup")
	}
}

func dnsTestServer(t *testing.T, rcode dnsmessage.RCode, authoritative, answer, wrongID bool) *net.UDPConn {
	t.Helper()
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, err := server.ReadFromUDP(buf)
			if err != nil {
				return
			}
			var q dnsmessage.Message
			if q.Unpack(buf[:n]) != nil || len(q.Questions) == 0 {
				continue
			}
			id := q.Header.ID
			if wrongID {
				id++
			}
			response := dnsmessage.Message{Header: dnsmessage.Header{ID: id, Response: true, Authoritative: authoritative, RCode: rcode}, Questions: q.Questions}
			if answer {
				response.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: q.Questions[0].Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60}, Body: &dnsmessage.AResource{A: [4]byte{127, 0, 0, 1}}}}
			}
			wire, err := response.Pack()
			if err == nil {
				_, _ = server.WriteToUDP(wire, addr)
			}
		}
	}()
	return server
}

func TestAnotherDNSAgainstPerl(t *testing.T) {
	perl, err := exec.LookPath("perl")
	if err != nil {
		t.Skip("Perl unavailable")
	}
	env := os.Environ()
	if lib := os.Getenv("PERL_DNS_LIB"); lib != "" {
		env = append(env, "PERL5LIB="+lib)
	}
	check := exec.Command(perl, "-MNet::DNS", "-e", "1")
	check.Env = env
	if out, err := check.CombinedOutput(); err != nil {
		if os.Getenv("PERL_DNS_LIB") != "" {
			t.Fatalf("Perl DNS unavailable: %v: %s", err, out)
		}
		t.Skip("Perl Net::DNS unavailable")
	}
	const script = `
use strict;
use warnings;
use Net::DNS;
use IO::Socket;
use IO::Select;
use Time::HiRes qw(sleep ualarm gettimeofday tv_interval);
my ($source, $port, $auth, $noerror, $nxdomain, $answers) = @ARGV;
open my $fh, '<', $source or die $!;
my $text = do { local $/; <$fh> };
my ($method) = $text =~ /(sub pingone \(\$\) \{.*?\n\})\n\nsub probevars/s or die "missing pingone";
{ package Oracle; sub pings { 1 } sub do_log {} }
eval "package Oracle; use Time::HiRes qw(sleep ualarm gettimeofday tv_interval); $method"; die $@ if $@;
my $obj = bless {}, 'Oracle';
my @times = $obj->pingone({addr=>'127.0.0.1', vars=>{
    lookup=>'example.test', mininterval=>0, recordtype=>'A', authoritative=>$auth,
    timeout=>1, port=>$port, ipversion=>4, protocol=>'udp',
    require_noerror=>$noerror, require_nxdomain=>$nxdomain, expect_text=>'', require_answers=>$answers
}});
print scalar @times;
`
	tests := []struct {
		name                              string
		rcode                             dnsmessage.RCode
		auth, answer, wrongID             bool
		requireAuth, requireOK, requireNX bool
		minAnswers                        int
	}{
		{"normal", dnsmessage.RCodeSuccess, false, false, false, false, false, false, 0},
		{"nxdomain-default", dnsmessage.RCodeNameError, false, false, false, false, false, false, 0},
		{"nxdomain-required", dnsmessage.RCodeNameError, false, false, false, false, false, true, 0},
		{"noerror-required", dnsmessage.RCodeNameError, false, false, false, false, true, false, 0},
		{"authoritative-missing", dnsmessage.RCodeSuccess, false, false, false, true, false, false, 0},
		{"authoritative-present", dnsmessage.RCodeSuccess, true, false, false, true, false, false, 0},
		{"answer-missing", dnsmessage.RCodeSuccess, false, false, false, false, false, false, 1},
		{"answer-present", dnsmessage.RCodeSuccess, false, true, false, false, false, false, 1},
		{"wrong-id", dnsmessage.RCodeSuccess, false, false, true, false, false, false, 0},
	}
	boolnum := func(v bool) string {
		if v {
			return "1"
		}
		return "0"
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := dnsTestServer(t, tt.rcode, tt.auth, tt.answer, tt.wrongID)
			port := server.LocalAddr().(*net.UDPAddr).Port
			p := AnotherDNSProbe{Name: "test", Host: "127.0.0.1", Count: 1, Interval: time.Second,
				Options: AnotherDNSOptions{Lookup: "example.test", RecordType: dnsmessage.TypeA, Port: port, IPVersion: 4, Timeout: time.Second, Authoritative: tt.requireAuth, RequireNoError: tt.requireOK, RequireNXDomain: tt.requireNX, RequireAnswers: tt.minAnswers}}
			msg, err := p.Once(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(perl, "-e", script, "../../SmokePing/lib/Smokeping/probes/AnotherDNS.pm", strconv.Itoa(port), boolnum(tt.requireAuth), boolnum(tt.requireOK), boolnum(tt.requireNX), strconv.Itoa(tt.minAnswers))
			cmd.Env = env
			result, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("Perl oracle: %v: %s", err, result)
			}
			got := "1"
			if msg.Data[0]["loss"] == float64(1) {
				got = "0"
			}
			if got != strings.TrimSpace(string(result)) {
				t.Fatalf("Go accepted=%s Perl accepted=%s", got, result)
			}
		})
	}
}

func TestAnotherDNSCancellation(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	p := AnotherDNSProbe{Name: "test", Host: "127.0.0.1", Count: 1, Interval: time.Second,
		Options: AnotherDNSOptions{Lookup: "example.test", RecordType: dnsmessage.TypeA, Port: server.LocalAddr().(*net.UDPAddr).Port, IPVersion: 4, Timeout: 30 * time.Second}}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = p.Once(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatal(fmt.Sprintf("cancellation failed: %v", err))
	}
}
