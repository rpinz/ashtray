package smokeping

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func TestDNSRequireNoError(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		exit         int
		strict       bool
		loss         float64
	}{
		{"noerror", ";; ->>HEADER<<- opcode: QUERY, status: NOERROR, id: 1", 0, true, 0},
		{"servfail", ";; ->>HEADER<<- opcode: QUERY, status: SERVFAIL, id: 1", 0, true, 1},
		{"nxdomain", ";; ->>HEADER<<- opcode: QUERY, status: NXDOMAIN, id: 1", 0, true, 1},
		{"missing status", "status: NOERROR,", 0, true, 1},
		{"nonzero exit", ";; ->>HEADER<<- opcode: QUERY, status: NOERROR, id: 1", 1, true, 1},
		{"legacy error status", ";; ->>HEADER<<- opcode: QUERY, status: SERVFAIL, id: 1", 0, false, 0},
		{"legacy nonzero", ";; ->>HEADER<<- opcode: QUERY, status: NOERROR, id: 1", 1, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "dig")
			script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' '%s' ';; Query time: 4 msec'\nexit %d\n", tc.output, tc.exit)
			if err := os.WriteFile(path, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			p := DNSProbe{Name: "dns", Command: path, Host: "resolver", Lookup: "example.com", Server: "127.0.0.1",
				Count: 1, Interval: time.Second, RequireNoError: tc.strict}
			msg, err := p.Once(context.Background())
			if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != tc.loss {
				t.Fatalf("got %#v, %v; want loss %v", msg, err, tc.loss)
			}
		})
	}
}

func TestDNSRequireNoErrorConfig(t *testing.T) {
	config := strings.Replace(minimalConfig, "+ FPing\nbinary = /usr/bin/fping", "+ DNS\nbinary = /usr/bin/dig", 1)
	config = strings.Replace(config, "probe = FPing", "probe = DNS\nrequire_noerror = 1", 1)
	config = strings.Replace(config, "++ router\nhost = router.example.net\nmenu", "++ router\nrequire_noerror = 0\nhost = router.example.net\nmenu", 1)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{false, true, true} {
		if got := cfg.Targets[i].DNSRequireNoError; got != want {
			t.Errorf("%s require_noerror = %v, want %v", cfg.Targets[i].Path, got, want)
		}
	}
	for _, value := range []string{"yes", "2", "-1"} {
		invalid := strings.Replace(config, "require_noerror = 1", "require_noerror = "+value, 1)
		if _, err := Parse(strings.NewReader(invalid)); err == nil || !strings.Contains(err.Error(), "require_noerror") {
			t.Errorf("accepted require_noerror %q: %v", value, err)
		}
	}
	invalidProbe := strings.Replace(config, "probe = DNS", "probe = FPing", 1)
	invalidProbe = strings.Replace(invalidProbe, "+ DNS\nbinary = /usr/bin/dig", "+ FPing\nbinary = /usr/bin/fping", 1)
	if _, err := Parse(strings.NewReader(invalidProbe)); err == nil {
		t.Fatal("accepted DNS status setting on FPing")
	}
}

func TestDNSRequireNoErrorRealDig(t *testing.T) {
	dig, err := exec.LookPath("dig")
	if err != nil {
		t.Skip("dig unavailable")
	}
	for _, tc := range []struct {
		name   string
		code   dnsmessage.RCode
		strict bool
		loss   float64
	}{
		{"success", dnsmessage.RCodeSuccess, true, 0},
		{"server failure", dnsmessage.RCodeServerFailure, true, 1},
		{"name error", dnsmessage.RCodeNameError, true, 1},
		{"legacy", dnsmessage.RCodeNameError, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := dnsTestServer(t, tc.code, false, false, false)
			wrapper := filepath.Join(t.TempDir(), "dig")
			script := fmt.Sprintf("#!/bin/sh\nexec %q -p %d \"$@\"\n", dig, server.LocalAddr().(*net.UDPAddr).Port)
			if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			p := DNSProbe{Name: "dns", Command: wrapper, Host: "127.0.0.1", Lookup: "example.com", Server: "127.0.0.1",
				Count: 1, Interval: time.Second, RequireNoError: tc.strict}
			msg, err := p.Once(context.Background())
			if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != tc.loss {
				t.Fatalf("real dig got %#v, %v; want loss %v", msg, err, tc.loss)
			}
		})
	}
}
