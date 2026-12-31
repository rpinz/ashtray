package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/smokeping"
)

func TestSmokePingSendEmailBootstrap(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	mails := make(chan string, 10)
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
				var message strings.Builder
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO"):
						_, _ = fmt.Fprint(conn, "250 mock\r\n")
					case strings.HasPrefix(line, "MAIL"), strings.HasPrefix(line, "RCPT"):
						message.WriteString(line)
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
							message.WriteString(line)
						}
						mails <- message.String()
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
	path := filepath.Join(dir, "config")
	text := fmt.Sprintf(`*** General ***
datadir = %s
mailhost = localhost
mailuser = local-alert-user
mailpass = local-alert-password
*** Database ***
step = 30
pings = 3
AVERAGE 0.5 1 100
*** Probes ***
+ SendEmail
from = source@example.test
to = target@example.test
subject = sender test
bodysize = 5
*** Targets ***
probe = SendEmail
slaves = agent1
port = %d
+ first
host = 127.0.0.1
+ second
host = 127.0.0.1
pings = 4
`, filepath.Join(dir, "data"), listener.Addr().(*net.TCPAddr).Port)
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
	wire, err := json.Marshal(assignments)
	if err != nil || strings.Contains(string(wire), "local-alert-user") || strings.Contains(string(wire), "local-alert-password") {
		t.Fatalf("unrelated alert credentials leaked into assignment: %s (%v)", wire, err)
	}
	cfg, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", assignments)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.SmokeSendEmailProbes) != 2 || cfg.SmokeSendEmailProbes[0].Port != listener.Addr().(*net.TCPAddr).Port ||
		cfg.SmokeSendEmailProbes[0].Options != assignments[0].Config.SendEmail.Options || cfg.SmokeSendEmailProbes[1].Count != 4 {
		t.Fatalf("unexpected SendEmail bootstrap: %+v", cfg.SmokeSendEmailProbes)
	}
	for _, probe := range cfg.SmokeSendEmailProbes {
		msg, err := probe.Once(context.Background())
		if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
			t.Fatalf("SendEmail result: %+v (%v)", msg, err)
		}
	}
	for i := 0; i < 7; i++ {
		select {
		case message := <-mails:
			if !strings.Contains(message, "RCPT TO:<target@example.test>") ||
				!strings.Contains(message, "Subject: sender test\r\n") {
				t.Fatalf("unexpected SMTP message: %q", message)
			}
		default:
			t.Fatal("SMTP message missing")
		}
	}
	if runtime.GOOS == "linux" {
		wire := fmt.Sprintf(`$VAR1 = {
 '__last'=>100,'General'=>{},'Database'=>{'step'=>30,'pings'=>3,'_table'=>[['AVERAGE','0.5','1','100']]},
 'Probes'=>{'SendEmail'=>{'forks'=>2,'timeout'=>5,'from'=>'remote@example.test',
   'to'=>'receiver@example.test','subject'=>'Perl fixture','bodysize'=>5,'port'=>25}},
 'Targets'=>{'probe'=>'SendEmail','first'=>{'host'=>'127.0.0.1','port'=>%d}}
};`, listener.Addr().(*net.TCPAddr).Port)
		remote, err := smokeping.DecodePerlSenderConfig(wire)
		if err != nil {
			t.Fatal(err)
		}
		perlCfg, err := LoadSmokePingPerlSenderConfiguration(dir, path, "agent1", remote)
		if err != nil || len(perlCfg.perlForkBatches) != 1 || len(perlCfg.SmokeSendEmailProbes) != 1 {
			t.Fatalf("Perl SendEmail bootstrap: %v", err)
		}
		probe := perlCfg.SmokeSendEmailProbes[0]
		batches, _, err := bindPerlForkBatches(perlCfg.perlForkBatches, []probeRunner{{probe.Name, probe.Run, probe.Once}})
		if err != nil || len(batches) != 1 {
			t.Fatalf("Perl SendEmail fork binding: %v", err)
		}
		if err := batches[0].runCycle(context.Background(), func(_ string, msg message.Message) error {
			if len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
				t.Errorf("Perl SendEmail failed: %+v", msg)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 3; i++ {
			select {
			case msg := <-mails:
				if !strings.Contains(msg, "RCPT TO:<receiver@example.test>") ||
					!strings.Contains(msg, "Subject: Perl fixture\r\n") ||
					strings.Contains(msg, "local-alert-password") {
					t.Fatalf("unexpected Perl SMTP message: %q", msg)
				}
			default:
				t.Fatal("Perl SendEmail message missing")
			}
		}
	}
	for _, change := range []func(*smokeping.SenderSendEmailConfig){
		func(c *smokeping.SenderSendEmailConfig) { c.Options.To = "target@example.test\nbinary = /bin/sh" },
		func(c *smokeping.SenderSendEmailConfig) { c.Options.From = "invalid" },
		func(c *smokeping.SenderSendEmailConfig) { c.Options.Subject = "" },
		func(c *smokeping.SenderSendEmailConfig) { c.Options.BodySize = 1048577 },
		func(c *smokeping.SenderSendEmailConfig) { c.Port = 0 },
		func(c *smokeping.SenderSendEmailConfig) { c.Port = 65536 },
	} {
		assignment := assignments[0]
		settings := *assignment.Config
		options := *settings.SendEmail
		settings.SendEmail = &options
		assignment.Config = &settings
		change(&options)
		if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignment}); err == nil {
			t.Errorf("accepted invalid SendEmail settings %+v", options)
		}
	}
	mismatch := assignments[1]
	settings := *mismatch.Config
	options := *settings.SendEmail
	options.Options.To = "other@example.test"
	settings.SendEmail, mismatch.Config = &options, &settings
	if _, err := LoadSmokePingSenderBootstrap(dir, path, "agent1", []smokeping.SenderAssignment{assignments[0], mismatch}); err == nil {
		t.Error("accepted inconsistent SendEmail probe settings")
	}
}
