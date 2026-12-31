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

func TestDNSRequireAnswers(t *testing.T) {
	for _, tc := range []struct {
		name, line string
		require    int
		exit       int
		loss       float64
	}{
		{"enough", ";; flags: qr rd ra; QUERY: 1, ANSWER: 2, AUTHORITY: 0, ADDITIONAL: 1", 2, 0, 0},
		{"too few", ";; flags: qr rd ra; QUERY: 1, ANSWER: 1, AUTHORITY: 0, ADDITIONAL: 1", 2, 0, 1},
		{"no answers", ";; flags: qr rd ra; QUERY: 1, ANSWER: 0, AUTHORITY: 0, ADDITIONAL: 1", 1, 0, 1},
		{"missing header", "ANSWER: 5,", 1, 0, 1},
		{"invalid count", ";; flags: qr; QUERY: 1, ANSWER: 999999, AUTHORITY: 0", 1, 0, 1},
		{"failed command", ";; flags: qr; QUERY: 1, ANSWER: 1, AUTHORITY: 0", 1, 1, 1},
		{"legacy", "ANSWER: 0,", 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "dig")
			script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' '%s' ';; Query time: 4 msec'\nexit %d\n", tc.line, tc.exit)
			if err := os.WriteFile(path, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			p := DNSProbe{Name: "dns", Command: path, Host: "resolver", Lookup: "example.com", Server: "127.0.0.1",
				Count: 1, Interval: time.Second, RequireAnswers: tc.require}
			msg, err := p.Once(context.Background())
			if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != tc.loss {
				t.Fatalf("got %#v, %v; want loss %v", msg, err, tc.loss)
			}
		})
	}
}

func TestDNSRequireAnswersConfig(t *testing.T) {
	config := strings.Replace(minimalConfig, "+ FPing\nbinary = /usr/bin/fping", "+ DNS\nbinary = /usr/bin/dig", 1)
	config = strings.Replace(config, "probe = FPing", "probe = DNS\nrequire_answers = 2", 1)
	config = strings.Replace(config, "++ router\nhost = router.example.net\nmenu", "++ router\nrequire_answers = 0\nhost = router.example.net\nmenu", 1)
	cfg, err := Parse(strings.NewReader(config))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{0, 2, 2} {
		if got := cfg.Targets[i].DNSRequireAnswers; got != want {
			t.Errorf("%s require_answers = %d, want %d", cfg.Targets[i].Path, got, want)
		}
	}
	for _, value := range []string{"-1", "65536", "yes", "1.5"} {
		invalid := strings.Replace(config, "require_answers = 2", "require_answers = "+value, 1)
		if _, err := Parse(strings.NewReader(invalid)); err == nil || !strings.Contains(err.Error(), "require_answers") {
			t.Errorf("accepted require_answers %q: %v", value, err)
		}
	}
	invalidProbe := strings.Replace(config, "probe = DNS", "probe = FPing", 1)
	invalidProbe = strings.Replace(invalidProbe, "+ DNS\nbinary = /usr/bin/dig", "+ FPing\nbinary = /usr/bin/fping", 1)
	if _, err := Parse(strings.NewReader(invalidProbe)); err == nil {
		t.Fatal("accepted DNS answer setting on FPing")
	}
}

func TestDNSRequireAnswersRealDig(t *testing.T) {
	dig, err := exec.LookPath("dig")
	if err != nil {
		t.Skip("dig unavailable")
	}
	for _, tc := range []struct {
		name    string
		answer  bool
		require int
		loss    float64
	}{
		{"answer", true, 1, 0},
		{"empty", false, 1, 1},
		{"not enough", true, 2, 1},
		{"legacy empty", false, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := dnsTestServer(t, dnsmessage.RCodeSuccess, false, tc.answer, false)
			wrapper := filepath.Join(t.TempDir(), "dig")
			script := fmt.Sprintf("#!/bin/sh\nexec %q -p %d \"$@\"\n", dig, server.LocalAddr().(*net.UDPAddr).Port)
			if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			p := DNSProbe{Name: "dns", Command: wrapper, Host: "127.0.0.1", Lookup: "example.com", Server: "127.0.0.1",
				Count: 1, Interval: time.Second, RequireNoError: true, RequireAnswers: tc.require}
			msg, err := p.Once(context.Background())
			if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != tc.loss {
				t.Fatalf("real dig got %#v, %v; want loss %v", msg, err, tc.loss)
			}
		})
	}
}
