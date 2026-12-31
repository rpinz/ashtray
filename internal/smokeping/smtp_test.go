package smokeping

import (
	"context"
	"fmt"
	"net"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rpinz/ashtray/internal/message"
)

func TestSMTPAlertDelivery(t *testing.T) {
	first, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	go func() {
		conn, err := first.Accept()
		if err == nil {
			_, _ = conn.Write([]byte("500 unavailable\r\n"))
			_ = conn.Close()
		}
	}()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	mail := make(chan string, 1)
	serverErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		client := textproto.NewConn(conn)
		if err := client.PrintfLine("220 localhost ESMTP"); err != nil {
			serverErr <- err
			return
		}
		var commands []string
		for {
			line, err := client.ReadLine()
			if err != nil {
				serverErr <- err
				return
			}
			commands = append(commands, line)
			switch {
			case strings.HasPrefix(line, "EHLO "):
				err = client.PrintfLine("250 localhost")
			case strings.HasPrefix(line, "MAIL FROM:"), strings.HasPrefix(line, "RCPT TO:"):
				err = client.PrintfLine("250 OK")
			case line == "DATA":
				if err = client.PrintfLine("354 send mail"); err == nil {
					var data []byte
					data, err = client.ReadDotBytes()
					if err == nil {
						mail <- strings.Join(commands, "\n") + "\n" + string(data)
						err = client.PrintfLine("250 queued")
					}
				}
			case line == "QUIT":
				serverErr <- client.PrintfLine("221 goodbye")
				return
			default:
				serverErr <- fmt.Errorf("unexpected SMTP command %q", line)
				return
			}
			if err != nil {
				serverErr <- err
				return
			}
		}
	}()
	input := strings.Replace(minimalConfig, "datadir = /data/smokeping", "datadir = /data/smokeping\nmailhost = "+first.Addr().String()+","+listener.Addr().String(), 1)
	section := strings.Replace(alertSection, "|/bin/true", "ops@example.net", 1)
	section = strings.Replace(section, "==0%,>20%", ">0%", 1)
	input = strings.Replace(input, "*** Targets ***", section+"*** Targets ***", 1)
	input = strings.Replace(input, "probe = FPing", "probe = FPing\nalerts = packetloss", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	output, err := NewAlertOutput(context.Background(), AlertOutputConfig{
		Target: cfg.Targets[0], Alerts: cfg.Alerts, Recipients: cfg.AlertRecipients, From: cfg.AlertFrom, MailHosts: cfg.MailHosts,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := output.Emit(message.Message{Type: "fping", Data: []map[string]any{
		{"host": cfg.Targets[0].Host, "loss": .5, "median": 4.0},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := <-serverErr; err != nil {
		t.Fatal(err)
	}
	data := <-mail
	for _, expected := range []string{"MAIL FROM:<alerts@example.net>", "RCPT TO:<ops@example.net>", "Subject: [SmokeAlert] packetloss was raised", "loss: 50%"} {
		if !strings.Contains(data, expected) {
			t.Errorf("SMTP message missing %q: %s", expected, data)
		}
	}
}

func TestSMTPFallbackToSendmail(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			_, _ = conn.Write([]byte("500 unavailable\r\n"))
			_ = conn.Close()
		}
	}()
	dir := t.TempDir()
	path, log := filepath.Join(dir, "sendmail"), filepath.Join(dir, "mail")
	if err := os.WriteFile(path, []byte("#!/bin/sh\ncat > \"$SMTP_FALLBACK\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SMTP_FALLBACK", log)
	output := &AlertOutput{ctx: context.Background(), config: AlertOutputConfig{
		From: "alerts@example.net", Sendmail: path, MailHosts: []string{listener.Addr().String()},
	}}
	if err := output.sendMail("test", []string{"ops@example.net"}, "hello\n"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil || string(data) != "hello\n" {
		t.Fatalf("fallback message %q: %v", data, err)
	}
}

func TestInvalidMailHosts(t *testing.T) {
	for _, value := range []string{"", "host:", "host:0", "host:65536", "host:abc", "-host", "host, ", "user@host", "host\nother"} {
		if _, err := parseMailHosts(value); err == nil {
			t.Errorf("accepted SMTP host %q", value)
		}
	}

}

func TestSMTPAuthConfig(t *testing.T) {
	input := strings.Replace(minimalConfig, "datadir = /data/smokeping",
		"datadir = /data/smokeping\nmailhost = localhost:2525\nmailuser = test-user\nmailpass = test-password", 1)
	cfg, err := Parse(strings.NewReader(input))
	if err != nil || len(cfg.MailHosts) != 1 || cfg.MailUser != "test-user" || cfg.MailPass != "test-password" {
		t.Fatalf("SMTP authentication configuration not parsed: %v", err)
	}
	for _, invalid := range []string{
		strings.Replace(input, "mailpass = test-password\n", "", 1),
		strings.Replace(input, "mailuser = test-user\n", "", 1),
		strings.Replace(input, "mailhost = localhost:2525\n", "", 1),
	} {
		if _, err := Parse(strings.NewReader(invalid)); err == nil {
			t.Error("incomplete SMTP authentication configuration accepted")
		}
	}
	invalid := strings.Replace(input, "mailpass = test-password", "mailpass = @SECRET@", 1)
	if _, err := Parse(strings.NewReader(invalid)); err == nil || strings.Contains(err.Error(), "@SECRET@") {
		t.Fatal("invalid SMTP password was accepted or disclosed in an error")
	}
}
