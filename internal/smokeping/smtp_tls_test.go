package smokeping

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSMTPRejectsUntrustedSTARTTLS(t *testing.T) {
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
			var line string
			line, err = text.ReadLine()
			if err == nil && line != "STARTTLS" {
				err = fmt.Errorf("unexpected SMTP command: %s", line)
			}
		}
		if err == nil {
			err = text.PrintfLine("220 start TLS")
		}
		if err == nil {
			err = tls.Server(conn, &tls.Config{Certificates: certServer.TLS.Certificates, MinVersion: tls.VersionTLS12}).Handshake()
		}
		done <- err
	}()
	dir := t.TempDir()
	path, marker := filepath.Join(dir, "sendmail"), filepath.Join(dir, "used")
	if err := os.WriteFile(path, []byte("#!/bin/sh\ntouch \"$SMTP_MARKER\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SMTP_MARKER", marker)
	output := &AlertOutput{ctx: context.Background(), config: AlertOutputConfig{
		From: "alerts@example.net", Sendmail: path, MailHosts: []string{listener.Addr().String()},
	}}
	err = output.sendMail("test", []string{"ops@example.net"}, "hello\n")
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("untrusted STARTTLS certificate accepted: %v", err)
	}
	<-done
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("sendmail fallback used after STARTTLS failure: %v", err)
	}
}
