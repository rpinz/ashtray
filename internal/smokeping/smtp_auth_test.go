package smokeping

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/smtp"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func TestSMTPAuthenticatedSTARTTLS(t *testing.T) {
	certServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer certServer.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		text := textproto.NewConn(conn)
		if err = text.PrintfLine("220 localhost ESMTP"); err == nil {
			_, err = text.ReadLine()
		}
		if err == nil {
			err = text.PrintfLine("250-localhost\r\n250 STARTTLS")
		}
		if err == nil {
			_, err = text.ReadLine()
		}
		if err == nil {
			err = text.PrintfLine("220 go ahead")
		}
		tlsConn := tls.Server(conn, &tls.Config{Certificates: certServer.TLS.Certificates, MinVersion: tls.VersionTLS12})
		if err == nil {
			err = tlsConn.Handshake()
		}
		text = textproto.NewConn(tlsConn)
		if err == nil {
			_, err = text.ReadLine()
		}
		if err == nil {
			err = text.PrintfLine("250-localhost\r\n250 AUTH PLAIN")
		}
		if err == nil {
			var line string
			line, err = text.ReadLine()
			fields := strings.Fields(line)
			if err == nil && (len(fields) != 3 || fields[0] != "AUTH" || fields[1] != "PLAIN") {
				err = fmt.Errorf("unexpected auth command")
			}
			if err == nil {
				var decoded []byte
				decoded, err = base64.StdEncoding.DecodeString(fields[2])
				if err == nil && string(decoded) != "\x00test-user\x00test-password" {
					err = errors.New("unexpected auth payload")
				}
			}
		}
		if err == nil {
			err = text.PrintfLine("235 authenticated")
		}
		for err == nil {
			var line string
			line, err = text.ReadLine()
			if err != nil {
				break
			}
			switch {
			case strings.HasPrefix(line, "MAIL FROM:"), strings.HasPrefix(line, "RCPT TO:"):
				err = text.PrintfLine("250 OK")
			case line == "DATA":
				if err = text.PrintfLine("354 send mail"); err == nil {
					_, err = text.ReadDotBytes()
				}
				if err == nil {
					err = text.PrintfLine("250 queued")
				}
			case line == "QUIT":
				err = text.PrintfLine("221 goodbye")
				done <- err
				return
			default:
				err = fmt.Errorf("unexpected SMTP command %q", line)
			}
		}
		done <- err
	}()
	conn, err := net.DialTimeout("tcp", listener.Addr().String(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	client, err := smtp.NewClient(conn, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(certServer.Certificate())
	err = sendSMTP(client, &tls.Config{ServerName: "127.0.0.1", RootCAs: roots, MinVersion: tls.VersionTLS12},
		"test-user", "test-password", "from@example.net", []string{"to@example.net"}, "hello\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSMTPAuthenticationRequiresTLS(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		text := textproto.NewConn(conn)
		_ = text.PrintfLine("220 localhost")
		_, _ = text.ReadLine()
		_ = text.PrintfLine("250-localhost\r\n250 AUTH PLAIN")
	}()
	output := &AlertOutput{ctx: context.Background(), config: AlertOutputConfig{
		From: "from@example.net", MailUser: "test-user", MailPass: "test-password",
		MailHosts: []string{listener.Addr().String()},
	}}
	err = output.sendMail("test", []string{"to@example.net"}, "hello\n")
	if err == nil || !strings.Contains(err.Error(), "requires STARTTLS") {
		t.Fatalf("plaintext authentication was not rejected: %v", err)
	}
	<-done
}
