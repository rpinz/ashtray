package smokeping

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestSendEmailConfig(t *testing.T) {
	input := `*** General ***
datadir = /data
*** Database ***
step = 60
pings = 3
AVERAGE 0.5 1 10
*** Probes ***
+ SendEmail
from = from@example.test
to = to@example.test
bodysize = 80
step = 30
*** Targets ***
probe = SendEmail
port = 2525
pings = 4
+ group
++ site
host = 127.0.0.1
`
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Probes["SendEmail"].SendEmail.Subject != "Test" || cfg.Probes["SendEmail"].SendEmail.BodySize != 80 || cfg.Targets[0].Port != 2525 || cfg.Targets[0].Pings != 4 {
		t.Fatalf("incorrect configuration: %+v %+v", cfg.Probes["SendEmail"], cfg.Targets[0])
	}
	for _, replacement := range []struct{ old, new string }{
		{"from = from@example.test\n", ""},
		{"to = to@example.test", "to = A <to@example.test>"},
		{"bodysize = 80", "bodysize = 1048577"},
		{"bodysize = 80", "bodysize = -1"},
		{"bodysize = 80", "subject = test\x01bad"},
		{"bodysize = 80", "subject = " + strings.Repeat("x", 201)},
		{"bodysize = 80", "subject = café"},
		{"bodysize = 80", "binary = /bin/sendmail"},
		{"bodysize = 80", "timeout = 5"},
		{"port = 2525", "port = 0"},
		{"host = 127.0.0.1", "host = bad:25"},
		{"pings = 4", "subject = target"},
	} {
		if _, err := Parse(strings.NewReader(strings.Replace(input, replacement.old, replacement.new, 1))); err == nil {
			t.Errorf("accepted %q", replacement.new)
		}
	}
	withoutPort := strings.Replace(input, "port = 2525\n", "", 1)
	cfg, err = Parse(strings.NewReader(withoutPort))
	if err != nil || cfg.Targets[0].Port != 25 {
		t.Fatalf("default port: %v %+v", err, cfg.Targets)
	}
	slave := "*** Slaves ***\nsecrets = secrets\n+ agent\n" +
		"display_name = Agent\ncolor = 112233\n++ override\nProbes.SendEmail.binary = /bin/sendmail\n"
	if _, err := Parse(strings.NewReader(strings.Replace(input, "*** Probes ***", slave+"*** Probes ***", 1))); err == nil {
		t.Fatal("accepted sender binary override")
	}
}

func TestSendEmailSMTP(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		dsn, reject, rejectData bool
	}{
		{"dsn", true, false, false}, {"no-dsn", false, false, false}, {"reject-recipient", true, true, false}, {"reject-data", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			result := make(chan string, 1)
			go func() {
				c, err := listener.Accept()
				if err != nil {
					result <- err.Error()
					return
				}
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(3 * time.Second))
				r := bufio.NewReader(c)
				var transcript strings.Builder
				fmt.Fprint(c, "220 mock ready\r\n")
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						break
					}
					transcript.WriteString(line)
					switch {
					case strings.HasPrefix(line, "EHLO"):
						if tc.dsn {
							fmt.Fprint(c, "250-mock\r\n250 DSN\r\n")
						} else {
							fmt.Fprint(c, "250 mock\r\n")
						}
					case strings.HasPrefix(line, "MAIL"):
						fmt.Fprint(c, "250 ok\r\n")
					case strings.HasPrefix(line, "RCPT"):
						if tc.reject {
							fmt.Fprint(c, "550 rejected\r\n")
						} else {
							fmt.Fprint(c, "250 ok\r\n")
						}
					case strings.HasPrefix(line, "DATA"):
						fmt.Fprint(c, "354 go\r\n")
						for {
							line, err = r.ReadString('\n')
							if err != nil || line == ".\r\n" {
								break
							}
							transcript.WriteString(line)
						}
						if tc.rejectData {
							fmt.Fprint(c, "550 rejected\r\n")
						} else {
							fmt.Fprint(c, "250 accepted\r\n")
						}
					case strings.HasPrefix(line, "QUIT"):
						fmt.Fprint(c, "221 bye\r\n")
						result <- transcript.String()
						return
					}
				}
				result <- transcript.String()
			}()
			p := SendEmailProbe{Name: "test", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Count: 1, Interval: time.Second, Options: SendEmailOptions{From: "from@example.test", To: "to@example.test", Subject: "hello", BodySize: 80}}
			m, err := p.Once(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			transcript := <-result
			loss := m.Data[0]["loss"].(float64)
			if tc.reject || tc.rejectData {
				if loss != 1 || (tc.reject && strings.Contains(transcript, "DATA")) || (tc.rejectData && !strings.Contains(transcript, "DATA")) {
					t.Fatalf("loss=%v transcript=%s", loss, transcript)
				}
				return
			}
			if loss != 0 || !strings.Contains(transcript, "MAIL FROM:<from@example.test>") || !strings.Contains(transcript, "Subject: hello\r\n\r\n"+strings.Repeat("A", 79)+"\r\nA\r\n") {
				t.Fatalf("loss=%v transcript=%s", loss, transcript)
			}
			if strings.Contains(transcript, "NOTIFY=NEVER") != tc.dsn {
				t.Fatalf("wrong DSN command: %s", transcript)
			}
		})
	}
}

func TestSendEmailAttemptTimeout(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	closed := make(chan struct{})
	go func() {
		c, err := listener.Accept()
		if err == nil {
			defer c.Close()
			_, _ = io.Copy(io.Discard, c)
		}
		close(closed)
	}()
	p := SendEmailProbe{Name: "test", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Count: 1, Interval: time.Second, Options: SendEmailOptions{From: "a@example.test", To: "b@example.test", Subject: "test"}}
	start := time.Now()
	m, err := p.Once(context.Background())
	if err != nil || m.Data[0]["loss"] != float64(1) || time.Since(start) > sendEmailTimeout+2*time.Second {
		t.Fatalf("timeout: %v %+v", err, m)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("timed-out connection not closed")
	}
}

func TestSendEmailResponseLimit(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		c, err := listener.Accept()
		if err == nil {
			defer c.Close()
			fmt.Fprint(c, "220 "+strings.Repeat("x", maxSendEmailResponse+1))
		}
	}()
	p := SendEmailProbe{Name: "test", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Count: 1, Interval: time.Second, Options: SendEmailOptions{From: "a@example.test", To: "b@example.test", Subject: "test"}}
	m, err := p.Once(context.Background())
	if err != nil || m.Data[0]["loss"] != float64(1) {
		t.Fatalf("oversized SMTP response: %v %+v", err, m)
	}
}

func TestSendEmailCancellation(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan struct{})
	closed := make(chan struct{})
	go func() {
		c, err := listener.Accept()
		if err != nil {
			close(closed)
			return
		}
		defer c.Close()
		close(accepted)
		_, _ = io.Copy(io.Discard, c)
		close(closed)
	}()
	p := SendEmailProbe{Name: "test", Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, Count: 1, Interval: time.Second, Options: SendEmailOptions{From: "a@example.test", To: "b@example.test", Subject: "test"}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := p.Once(ctx); done <- err }()
	<-accepted
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation blocked")
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("connection not closed")
	}
}
