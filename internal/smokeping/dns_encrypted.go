package smokeping

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"golang.org/x/net/dns/dnsmessage"
)

const maxDNSWireMessage = 65535

var encryptedDNSTypes = map[string]dnsmessage.Type{
	"A": dnsmessage.TypeA, "AAAA": dnsmessage.TypeAAAA, "CNAME": dnsmessage.TypeCNAME,
	"MX": dnsmessage.TypeMX, "NS": dnsmessage.TypeNS, "PTR": dnsmessage.TypePTR,
	"SOA": dnsmessage.TypeSOA, "SRV": dnsmessage.TypeSRV, "TXT": dnsmessage.TypeTXT,
}

func validateEncryptedDNSOptions(transport, server, endpoint, tlsServerName, recordType string, port int) error {
	if transport != "dot" && transport != "doh" {
		return errors.New("transport must be dot or doh")
	}
	if recordType != "" {
		if _, ok := encryptedDNSTypes[recordType]; !ok {
			return errors.New("unsupported DNS record type")
		}
	}
	if transport == "dot" {
		if server == "" || endpoint != "" || port < 1 || port > 65535 {
			return errors.New("DNS-over-TLS requires a server and valid port")
		}
		if ip := net.ParseIP(server); ip == nil {
			if _, err := dnsmessage.NewName(dnsAbsoluteName(server)); err != nil {
				return errors.New("invalid DNS-over-TLS server name")
			}
		}
		if tlsServerName != "" && !validTLSServerName(tlsServerName) {
			return errors.New("invalid DNS-over-TLS TLS server name")
		}
		return nil
	}
	if server != "" || tlsServerName != "" || port != 0 || len(endpoint) > 2048 {
		return errors.New("DNS-over-HTTPS requires only an endpoint URL")
	}
	u, err := url.ParseRequestURI(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Fragment != "" || u.Opaque != "" {
		return errors.New("DNS-over-HTTPS endpoint must be an absolute HTTPS URL without credentials or fragment")
	}
	return nil
}

func validTLSServerName(name string) bool {
	if strings.ContainsAny(name, " \t\r\n/") || strings.HasPrefix(name, "-") {
		return false
	}
	if net.ParseIP(name) != nil {
		return true
	}
	_, err := dnsmessage.NewName(dnsAbsoluteName(name))
	return err == nil
}

func encryptedDNSQuery(lookup, recordType string) ([]byte, dnsmessage.Message, error) {
	name, err := dnsmessage.NewName(dnsAbsoluteName(lookup))
	if err != nil {
		return nil, dnsmessage.Message{}, fmt.Errorf("invalid DNS lookup name: %w", err)
	}
	if recordType == "" {
		recordType = "A"
	}
	qtype, ok := encryptedDNSTypes[recordType]
	if !ok {
		return nil, dnsmessage.Message{}, errors.New("unsupported DNS record type")
	}
	var id [2]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, dnsmessage.Message{}, fmt.Errorf("generate DNS query ID: %w", err)
	}
	query := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: binary.BigEndian.Uint16(id[:]), RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: name, Type: qtype, Class: dnsmessage.ClassINET}},
	}
	wire, err := query.Pack()
	if err != nil {
		return nil, dnsmessage.Message{}, fmt.Errorf("encode DNS query: %w", err)
	}
	return wire, query, nil
}

func validateDNSQuestion(lookup, recordType string) error {
	name, err := dnsmessage.NewName(dnsAbsoluteName(lookup))
	if err != nil {
		return fmt.Errorf("invalid DNS lookup name: %w", err)
	}
	if recordType == "" {
		recordType = "A"
	}
	qtype, ok := encryptedDNSTypes[recordType]
	if !ok {
		return errors.New("unsupported DNS record type")
	}
	_, err = (&dnsmessage.Message{Questions: []dnsmessage.Question{{Name: name, Type: qtype, Class: dnsmessage.ClassINET}}}).Pack()
	return err
}

func validateEncryptedDNSResponse(wire []byte, query dnsmessage.Message, minAnswers int, requireNoError bool) error {
	if len(wire) < 12 || len(wire) > maxDNSWireMessage {
		return errors.New("DNS response has invalid wire length")
	}
	var response dnsmessage.Message
	if err := response.Unpack(wire); err != nil {
		return fmt.Errorf("decode DNS response: %w", err)
	}
	if !response.Header.Response || response.Header.ID != query.Header.ID || response.Header.Truncated ||
		response.Header.OpCode != query.Header.OpCode || len(response.Questions) != 1 ||
		!sameDNSQuestion(response.Questions[0], query.Questions[0]) {
		return errors.New("DNS response does not match the query")
	}
	if requireNoError && response.Header.RCode != dnsmessage.RCodeSuccess {
		return fmt.Errorf("DNS response returned %s", response.Header.RCode)
	}
	if len(response.Answers) < minAnswers {
		return fmt.Errorf("DNS response has %d answers; requires %d", len(response.Answers), minAnswers)
	}
	return nil
}

func sameDNSQuestion(got, want dnsmessage.Question) bool {
	return strings.EqualFold(got.Name.String(), want.Name.String()) && got.Type == want.Type && got.Class == want.Class
}

func (p DNSProbe) onceEncrypted(ctx context.Context, timeout time.Duration) (message.Message, error) {
	if err := p.validate(); err != nil {
		return message.Message{}, err
	}
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	values := make([]float64, 0, p.Count)
	var tlsConn *tls.Conn
	var client *http.Client
	if p.Transport == "dot" {
		setup, cancel := context.WithTimeout(ctx, timeout)
		conn, err := (&net.Dialer{}).DialContext(setup, "tcp", net.JoinHostPort(p.Server, strconv.Itoa(p.Port)))
		if err == nil {
			serverName := p.TLSServerName
			if serverName == "" {
				serverName = p.Server
			}
			serverName = strings.TrimSuffix(serverName, ".")
			tlsConn = tls.Client(conn, &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12})
			err = tlsConn.HandshakeContext(setup)
			if err != nil {
				_ = conn.Close()
			}
		}
		cancel()
		if ctx.Err() != nil {
			if tlsConn != nil {
				_ = tlsConn.Close()
			}
			return message.Message{}, ctx.Err()
		}
		if err != nil {
			logging.Printf("ashtray.smokeping.dns", "WARNING", "probe %q: DNS-over-TLS connection failed: %v", p.Name, err)
			return sampleMessage(p.Name, p.Host, p.Count, ts, values)
		}
		defer tlsConn.Close()
		stop := context.AfterFunc(ctx, func() { _ = tlsConn.Close() })
		defer stop()
	} else {
		client = &http.Client{
			Transport: &http.Transport{
				Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
				DisableCompression: true, ResponseHeaderTimeout: timeout, MaxResponseHeaderBytes: 16 << 10,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		defer client.CloseIdleConnections()
	}

	for i := 0; i < p.Count; i++ {
		attempt, cancel := context.WithTimeout(ctx, timeout)
		wire, query, err := encryptedDNSQuery(p.Lookup, p.RecordType)
		if err != nil {
			cancel()
			return message.Message{}, err
		}
		start := time.Now()
		var response []byte
		if p.Transport == "dot" {
			response, err = exchangeDoT(attempt, tlsConn, wire)
		} else {
			response, err = exchangeDoH(attempt, client, p.Endpoint, wire)
		}
		elapsed := time.Since(start)
		if err == nil {
			err = validateEncryptedDNSResponse(response, query, p.RequireAnswers, p.RequireNoError)
		}
		timedOut := errors.Is(attempt.Err(), context.DeadlineExceeded)
		cancel()
		if ctx.Err() != nil {
			return message.Message{}, ctx.Err()
		}
		if err != nil {
			if timedOut {
				logging.Printf("ashtray.smokeping.dns", "WARNING", "probe %q: %s attempt %d timed out after %s", p.Name, p.Transport, i+1, timeout)
			} else if p.Transport == "doh" {
				logging.Printf("ashtray.smokeping.dns", "WARNING", "probe %q: doh attempt %d request or response failed", p.Name, i+1)
			} else {
				detail := err.Error()
				if len(detail) > 512 {
					detail = detail[:512] + "..."
				}
				logging.Printf("ashtray.smokeping.dns", "WARNING", "probe %q: %s attempt %d failed: %s", p.Name, p.Transport, i+1, detail)
			}
			continue
		}
		latency := float64(elapsed) / float64(time.Millisecond)
		if math.IsNaN(latency) || math.IsInf(latency, 0) || latency < 0 {
			return message.Message{}, errors.New("invalid encrypted DNS latency")
		}
		values = append(values, latency)
	}
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

func exchangeDoT(ctx context.Context, conn *tls.Conn, query []byte) ([]byte, error) {
	if len(query) < 12 || len(query) > maxDNSWireMessage {
		return nil, errors.New("DNS query has invalid wire length")
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return nil, errors.New("DNS-over-TLS attempt has no deadline")
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, fmt.Errorf("set DNS-over-TLS deadline: %w", err)
	}
	var prefix [2]byte
	binary.BigEndian.PutUint16(prefix[:], uint16(len(query)))
	if _, err := conn.Write(append(prefix[:], query...)); err != nil {
		return nil, fmt.Errorf("write DNS-over-TLS query: %w", err)
	}
	if _, err := io.ReadFull(conn, prefix[:]); err != nil {
		return nil, fmt.Errorf("read DNS-over-TLS length: %w", err)
	}
	n := int(binary.BigEndian.Uint16(prefix[:]))
	if n < 12 {
		return nil, errors.New("DNS-over-TLS response is too short")
	}
	response := make([]byte, n)
	if _, err := io.ReadFull(conn, response); err != nil {
		return nil, fmt.Errorf("read DNS-over-TLS response: %w", err)
	}
	return response, nil
}

func exchangeDoH(ctx context.Context, client *http.Client, endpoint string, query []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(query))
	if err != nil {
		return nil, fmt.Errorf("create DNS-over-HTTPS request: %w", err)
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	response, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("send DNS-over-HTTPS request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("DNS-over-HTTPS returned HTTP status %d", response.StatusCode)
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/dns-message" {
		return nil, errors.New("DNS-over-HTTPS returned an invalid content type")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxDNSWireMessage+1))
	if err != nil {
		return nil, fmt.Errorf("read DNS-over-HTTPS response: %w", err)
	}
	if len(body) > maxDNSWireMessage {
		return nil, errors.New("DNS-over-HTTPS response exceeds the DNS wire limit")
	}
	return body, nil
}
