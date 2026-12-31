package smokeping

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
)

func parseMailHosts(input string) ([]string, error) {
	var result []string
	for _, raw := range strings.Split(input, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.ContainsAny(raw, " \t\r\n/@") || strings.HasPrefix(raw, "-") {
			return nil, fmt.Errorf("invalid SMTP host %q", raw)
		}
		host, port := raw, "25"
		if ip := net.ParseIP(raw); ip != nil {
			host = raw
		} else if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
			host = strings.TrimSuffix(strings.TrimPrefix(raw, "["), "]")
			if net.ParseIP(host) == nil {
				return nil, fmt.Errorf("invalid SMTP host %q", raw)
			}
		} else if strings.Contains(raw, ":") {
			var err error
			host, port, err = net.SplitHostPort(raw)
			if err != nil {
				return nil, fmt.Errorf("invalid SMTP host %q", raw)
			}
		}
		n, err := strconv.Atoi(port)
		if host == "" || strings.ContainsAny(host, "[]") || !digitsValue.MatchString(port) ||
			err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("invalid SMTP host %q", raw)
		}
		result = append(result, net.JoinHostPort(host, port))
		if len(result) > 100 {
			return nil, errors.New("more than 100 SMTP hosts are not supported")
		}
	}
	return result, nil
}

func (o *AlertOutput) sendMail(name string, recipients []string, body string) error {
	if len(o.config.MailHosts) > 0 {
		ctx, cancel := context.WithTimeout(o.ctx, 30*time.Second)
		defer cancel()
		var failures []error
		for _, address := range o.config.MailHosts {
			dialer := net.Dialer{Timeout: 5 * time.Second}
			conn, err := dialer.DialContext(ctx, "tcp", address)
			if err != nil {
				failures = append(failures, fmt.Errorf("SMTP %s: %w", address, err))
				logging.Printf("ashtray.smokeping.alerts", "WARNING", "alert %q: SMTP %s unavailable: %v", name, address, err)
				continue
			}
			if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				conn.Close()
				return fmt.Errorf("SMTP %s: %w", address, err)
			}
			stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
			host, _, _ := net.SplitHostPort(address)
			client, err := smtp.NewClient(conn, host)
			if err != nil {
				stop()
				conn.Close()
				failures = append(failures, fmt.Errorf("SMTP %s: %w", address, err))
				logging.Printf("ashtray.smokeping.alerts", "WARNING", "alert %q: SMTP %s unavailable: %v", name, address, err)
				continue
			}
			if err := conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
				stop()
				client.Close()
				return fmt.Errorf("SMTP %s: %w", address, err)
			}
			err = sendSMTP(client, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}, o.config.MailUser, o.config.MailPass, o.config.From, recipients, body)
			stop()
			_ = client.Close()
			if err != nil {
				return fmt.Errorf("alert %q SMTP %s: %w", name, address, err)
			}
			return nil
		}
		if ctx.Err() != nil {
			return fmt.Errorf("alert %q SMTP: %w", name, ctx.Err())
		}
		logging.Printf("ashtray.smokeping.alerts", "WARNING", "alert %q: SMTP hosts unavailable; trying sendmail: %v", name, errors.Join(failures...))
		if err := o.sendMailCommand(name, recipients, body); err != nil {
			return errors.Join(append(failures, err)...)
		}
		return nil
	}
	return o.sendMailCommand(name, recipients, body)
}

func sendSMTP(client *smtp.Client, tlsConfig *tls.Config, username, password, from string, recipients []string, body string) error {
	startTLS, _ := client.Extension("STARTTLS")
	if startTLS {
		if err := client.StartTLS(tlsConfig); err != nil {
			return err
		}
	}
	if username != "" {
		if !startTLS {
			return errors.New("SMTP authentication requires STARTTLS")
		}
		if err := client.Auth(smtp.PlainAuth("", username, password, tlsConfig.ServerName)); err != nil {
			return fmt.Errorf("SMTP PLAIN authentication: %w", err)
		}
	}
	if err := client.Mail(from); err != nil {
		return err
	}
	for _, recipient := range recipients {
		if err := client.Rcpt(recipient); err != nil {
			return err
		}
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := writer.Write([]byte(body)); err != nil {
		_ = writer.Close()
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	return client.Quit()
}

func (o *AlertOutput) sendMailCommand(name string, recipients []string, body string) error {
	command := o.config.Sendmail
	if command == "" {
		command = "/usr/lib/sendmail"
	}
	return o.runCommand(name, command, []string{"-f", o.config.From, strings.Join(recipients, ",")}, body)
}
