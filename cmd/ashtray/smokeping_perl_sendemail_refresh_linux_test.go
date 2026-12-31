//go:build linux

package main

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/app"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestPerlSendEmailForkConfigRefresh(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	mails := make(chan string, 64)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
				reader := bufio.NewReader(conn)
				_, _ = fmt.Fprint(conn, "220 mock\r\n")
				var body strings.Builder
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO"):
						_, _ = fmt.Fprint(conn, "250 mock\r\n")
					case strings.HasPrefix(line, "MAIL"), strings.HasPrefix(line, "RCPT"):
						body.WriteString(line)
						_, _ = fmt.Fprint(conn, "250 ok\r\n")
					case strings.HasPrefix(line, "DATA"):
						_, _ = fmt.Fprint(conn, "354 go\r\n")
						for {
							line, err = reader.ReadString('\n')
							if err != nil {
								return
							}
							if line == ".\r\n" {
								break
							}
							body.WriteString(line)
						}
						select {
						case mails <- body.String():
						default:
						}
						_, _ = fmt.Fprint(conn, "250 accepted\r\n")
					case strings.HasPrefix(line, "QUIT"):
						_, _ = fmt.Fprint(conn, "221 bye\r\n")
						return
					}
				}
			}()
		}
	}()
	dir := t.TempDir()
	local, secret := filepath.Join(dir, "config"), filepath.Join(dir, "secret")
	text := fmt.Sprintf(`*** General ***
datadir = %s
*** Database ***
step = 1
pings = 1
AVERAGE 0.5 1 100
*** Probes ***
+ SendEmail
from = local@example.test
to = local@example.test
*** Targets ***
probe = SendEmail
+ local
host = localhost
`, filepath.Join(dir, "data"))
	if err := os.WriteFile(local, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	delivered := make(chan struct{}, 64)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		select {
		case delivered <- struct{}{}:
		default:
		}
		_, _ = fmt.Fprintln(w, "OK")
	}))
	defer receiver.Close()
	config := func(generation int, recipient string) smokeping.PerlSenderConfiguration {
		t.Helper()
		wire := fmt.Sprintf(`$VAR1 = {
 '__last'=>%d,'General'=>{},'Database'=>{'step'=>1,'pings'=>1,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'SendEmail'=>{'forks'=>%d,'timeout'=>5,'from'=>'sender@example.test','to'=>'%s','subject'=>'fixture'}},
 'Targets'=>{'probe'=>'SendEmail','site'=>{'host'=>'127.0.0.1','port'=>%d}}
};`, generation, 102-generation, recipient, listener.Addr().(*net.TCPAddr).Port)
		value, err := smokeping.DecodePerlSenderConfig(wire)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	first, second := config(100, "first@example.test"), config(101, "second@example.test")
	cfg, err := app.LoadSmokePingPerlSenderConfiguration(dir, local, "agent1", first)
	if err != nil {
		t.Fatal(err)
	}
	configureLegacySmokeSender(&cfg, receiver.URL, "agent1", secret)
	output, err := smokeping.NewSlaveOutput(context.Background(), *cfg.SmokeSlave)
	if err != nil {
		t.Fatal(err)
	}
	if err := output.AcceptPerlSenderConfig(first); err != nil {
		t.Fatal(err)
	}
	var changed atomic.Bool
	fetch := func(_ context.Context, generation int64) (*smokeping.PerlSenderConfiguration, error) {
		if changed.Load() && generation == 100 {
			return &second, nil
		}
		return nil, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runPerlConfigSender(ctx, cfg, first, local, "agent1", 50*time.Millisecond, fetch, nil) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("sender stopped: %v", err)
		}
	}()
	deadline := time.After(8 * time.Second)
	firstMail, firstDelivery, secondMail := false, false, false
	for {
		select {
		case mail := <-mails:
			if strings.Contains(mail, "RCPT TO:<first@example.test>") {
				firstMail = true
			} else if strings.Contains(mail, "RCPT TO:<second@example.test>") {
				secondMail = true
			}
		case <-delivered:
			if firstMail && !changed.Load() {
				firstDelivery = true
				changed.Store(true)
			} else if firstDelivery && secondMail {
				return
			}
		case <-deadline:
			t.Fatalf("SendEmail refresh incomplete: first mail=%v delivery=%v second mail=%v", firstMail, firstDelivery, secondMail)
		}
	}
}
