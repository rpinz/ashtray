package smokeping

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

const maxSendEmailBody = 1024 * 1024
const sendEmailTimeout = 5 * time.Second
const maxSendEmailResponse = 64 * 1024

var sendEmailHost = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)
var sendEmailAddress = regexp.MustCompile("^[A-Za-z0-9.!#$%&'*+/=?^_`{|}~-]+@[A-Za-z0-9.-]+$")

// SendEmailOptions contains probe-wide mail settings.
type SendEmailOptions struct {
	From, To, Subject string
	BodySize          int
}

func (o SendEmailOptions) validate() error {
	for _, address := range []string{o.From, o.To} {
		parsed, err := mail.ParseAddress(address)
		if len(address) > 254 || !sendEmailAddress.MatchString(address) || err != nil || parsed.Address != address {
			return errors.New("SendEmail requires valid single ASCII from and to addresses")
		}
	}
	if len(o.Subject) == 0 || len(o.Subject) > 200 {
		return errors.New("SendEmail subject must contain 1 to 200 printable ASCII characters")
	}
	for _, c := range o.Subject {
		if c < 32 || c > 126 {
			return errors.New("SendEmail subject must contain printable ASCII characters")
		}
	}
	if o.BodySize < 0 || o.BodySize > maxSendEmailBody {
		return errors.New("SendEmail bodysize must be between 0 and 1048576")
	}
	return nil
}

func validateSendEmailHost(host string) error {
	if net.ParseIP(host) != nil {
		return nil
	}
	if len(host) == 0 || len(host) > 253 || !sendEmailHost.MatchString(host) {
		return errors.New("invalid SendEmail host")
	}
	return nil
}

// SendEmailProbe sends one email for each attempt.
type SendEmailProbe struct {
	Name, Host  string
	Port, Count int
	Interval    time.Duration
	Options     SendEmailOptions
}

type boundedSMTPConn struct {
	net.Conn
	remaining int
}

func (c *boundedSMTPConn) Read(p []byte) (int, error) {
	if c.remaining == 0 {
		return 0, errors.New("SMTP response limit exceeded")
	}
	if len(p) > c.remaining {
		p = p[:c.remaining]
	}
	n, err := c.Conn.Read(p)
	c.remaining -= n
	return n, err
}

func (p SendEmailProbe) validate() error {
	if p.Name == "" || p.Port < 1 || p.Port > 65535 || p.Count < 1 || p.Count > 1000 || p.Interval <= 0 {
		return errors.New("invalid SendEmail probe")
	}
	if err := validateSendEmailHost(p.Host); err != nil {
		return err
	}
	return p.Options.validate()
}

func (p SendEmailProbe) mailContent() string {
	var b strings.Builder
	fmt.Fprintf(&b, "From: <%s>\r\nTo: <%s>\r\nSubject: %s\r\n\r\n", p.Options.From, p.Options.To, p.Options.Subject)
	if p.Options.BodySize == 0 {
		b.WriteString("This is a test email sent by SmokePing to check the speed of an SMTP server.\r\n")
	} else {
		for remaining := p.Options.BodySize; remaining > 0; {
			n := min(remaining, 79)
			b.WriteString(strings.Repeat("A", n))
			b.WriteString("\r\n")
			remaining -= n
		}
	}
	return b.String()
}

func (p SendEmailProbe) send(ctx context.Context, content string) error {
	ctx, cancel := context.WithTimeout(ctx, sendEmailTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(p.Host, strconv.Itoa(p.Port)))
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	client, err := smtp.NewClient(&boundedSMTPConn{Conn: conn, remaining: maxSendEmailResponse}, p.Host)
	if err != nil {
		return err
	}
	defer client.Close()
	if err := client.Mail(p.Options.From); err != nil {
		return err
	}
	if ok, _ := client.Extension("DSN"); ok {
		id, err := client.Text.Cmd("RCPT TO:<%s> NOTIFY=NEVER", p.Options.To)
		if err != nil {
			return err
		}
		client.Text.StartResponse(id)
		_, _, err = client.Text.ReadResponse(25)
		client.Text.EndResponse(id)
		if err != nil {
			return err
		}
	} else if err := client.Rcpt(p.Options.To); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := writer.Write([]byte(content)); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	_ = client.Quit()
	return nil
}

// Once performs one measurement cycle; SMTP errors are packet loss.
func (p SendEmailProbe) Once(ctx context.Context) (message.Message, error) {
	if err := p.validate(); err != nil {
		return message.Message{}, err
	}
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	values := make([]float64, 0, p.Count)
	content := p.mailContent()
	for i := 0; i < p.Count; i++ {
		start := time.Now()
		err := p.send(ctx, content)
		if ctx.Err() != nil {
			return message.Message{}, ctx.Err()
		}
		if err != nil {
			logging.Printf("ashtray.smokeping.sendemail", "WARNING", "probe %q: SMTP attempt failed: %v", p.Name, err)
			continue
		}
		values = append(values, float64(time.Since(start))/float64(time.Millisecond))
	}
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

// Run repeatedly measures and emits SendEmail results.
func (p SendEmailProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	if err := p.validate(); err != nil {
		return err
	}
	return probe.RunTimed(ctx, p.Interval, p.Once, emit)
}
