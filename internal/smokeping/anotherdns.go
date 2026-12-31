package smokeping

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
	"golang.org/x/net/dns/dnsmessage"
)

// AnotherDNSOptions contains the supported inherited AnotherDNS settings.
type AnotherDNSOptions struct {
	Lookup                        string
	RecordType                    dnsmessage.Type
	Port, IPVersion               int
	Timeout, MinInterval          time.Duration
	Authoritative, RequireNoError bool
	RequireNXDomain               bool
	RequireAnswers                int
}

var anotherDNSTypes = map[string]dnsmessage.Type{
	"A": dnsmessage.TypeA, "AAAA": dnsmessage.TypeAAAA, "CNAME": dnsmessage.TypeCNAME,
	"MX": dnsmessage.TypeMX, "NS": dnsmessage.TypeNS, "PTR": dnsmessage.TypePTR,
	"SOA": dnsmessage.TypeSOA, "SRV": dnsmessage.TypeSRV, "TXT": dnsmessage.TypeTXT,
}

func parseAnotherDNSOptions(values map[string]string, lookup string) (AnotherDNSOptions, error) {
	options := AnotherDNSOptions{Lookup: lookup, RecordType: dnsmessage.TypeA, Port: 53, IPVersion: 4, Timeout: 5 * time.Second, MinInterval: 500 * time.Millisecond}
	name, err := dnsmessage.NewName(dnsAbsoluteName(lookup))
	if err != nil {
		return AnotherDNSOptions{}, fmt.Errorf("invalid AnotherDNS lookup: %w", err)
	}
	if _, err := (&dnsmessage.Message{Questions: []dnsmessage.Question{{Name: name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}).Pack(); err != nil {
		return AnotherDNSOptions{}, fmt.Errorf("invalid AnotherDNS lookup: %w", err)
	}
	for key, dst := range map[string]*bool{"authoritative": &options.Authoritative, "require_noerror": &options.RequireNoError, "require_nxdomain": &options.RequireNXDomain} {
		if value, ok := values[key]; ok {
			if value != "0" && value != "1" {
				return AnotherDNSOptions{}, fmt.Errorf("invalid AnotherDNS %s", key)
			}
			*dst = value == "1"
		}
	}
	if options.RequireNoError && options.RequireNXDomain {
		return AnotherDNSOptions{}, errors.New("AnotherDNS require_noerror and require_nxdomain cannot both be enabled")
	}
	if value, ok := values["recordtype"]; ok {
		var valid bool
		options.RecordType, valid = anotherDNSTypes[value]
		if !valid {
			return AnotherDNSOptions{}, errors.New("unsupported AnotherDNS recordtype")
		}
	}
	if value, ok := values["protocol"]; ok && !strings.EqualFold(value, "udp") {
		return AnotherDNSOptions{}, errors.New("AnotherDNS currently supports only UDP")
	}
	if value, ok := values["ipversion"]; ok {
		if value != "4" && value != "6" {
			return AnotherDNSOptions{}, errors.New("invalid AnotherDNS ipversion")
		}
		options.IPVersion, _ = strconv.Atoi(value)
	}
	options.Timeout, options.MinInterval, err = parseAnotherNetworkTiming(values)
	if err != nil {
		return AnotherDNSOptions{}, fmt.Errorf("AnotherDNS: %w", err)
	}
	if value, ok := values["require_answers"]; ok {
		n, err := strconv.Atoi(value)
		if err != nil || !digitsValue.MatchString(value) || n > 65535 {
			return AnotherDNSOptions{}, errors.New("invalid AnotherDNS require_answers")
		}
		options.RequireAnswers = n
	}
	return options, nil
}

func dnsAbsoluteName(name string) string {
	if strings.HasSuffix(name, ".") {
		return name
	}
	return name + "."
}

// AnotherDNSProbe makes single-attempt UDP DNS measurements.
type AnotherDNSProbe struct {
	Name, Host string
	Count      int
	Interval   time.Duration
	Options    AnotherDNSOptions
}

// Once performs one AnotherDNS measurement cycle.
func (p AnotherDNSProbe) Once(ctx context.Context) (message.Message, error) {
	opts := p.Options
	name, err := dnsmessage.NewName(dnsAbsoluteName(opts.Lookup))
	if err != nil || p.Name == "" || p.Host == "" || p.Count < 1 || p.Count > 1000 ||
		p.Interval <= 0 || opts.Port < 1 || opts.Port > 65535 || (opts.IPVersion != 4 && opts.IPVersion != 6) ||
		opts.Timeout <= 0 || opts.MinInterval < 0 || opts.RequireAnswers < 0 || opts.RequireNoError && opts.RequireNXDomain {
		return message.Message{}, errors.New("invalid SmokePing AnotherDNS probe")
	}
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	values := make([]float64, 0, p.Count)
	network := "udp" + strconv.Itoa(opts.IPVersion)
	conn, err := (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(p.Host, strconv.Itoa(opts.Port)))
	if err != nil {
		if ctx.Err() != nil {
			return message.Message{}, ctx.Err()
		}
		logging.Printf("ashtray.smokeping.anotherdns", "WARNING", "probe %q: DNS connection failed: %v", p.Name, err)
		return sampleMessage(p.Name, p.Host, p.Count, ts, values)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	var previous time.Time
	for i := 0; i < p.Count; i++ {
		if !previous.IsZero() {
			delay := time.Until(previous.Add(opts.MinInterval))
			if delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return message.Message{}, ctx.Err()
				case <-timer.C:
				}
			}
		}
		var id [2]byte
		if _, err := rand.Read(id[:]); err != nil {
			return message.Message{}, fmt.Errorf("generate DNS query ID: %w", err)
		}
		query := dnsmessage.Message{
			Header:    dnsmessage.Header{ID: binary.BigEndian.Uint16(id[:]), RecursionDesired: !opts.Authoritative},
			Questions: []dnsmessage.Question{{Name: name, Type: opts.RecordType, Class: dnsmessage.ClassINET}},
		}
		packet, err := query.Pack()
		if err != nil {
			return message.Message{}, fmt.Errorf("encode DNS query: %w", err)
		}
		previous = time.Now()
		if err := conn.SetDeadline(previous.Add(opts.Timeout)); err != nil {
			return message.Message{}, fmt.Errorf("set DNS deadline: %w", err)
		}
		if ctx.Err() != nil {
			return message.Message{}, ctx.Err()
		}
		if _, err := conn.Write(packet); err != nil {
			if ctx.Err() != nil {
				return message.Message{}, ctx.Err()
			}
			logging.Printf("ashtray.smokeping.anotherdns", "WARNING", "probe %q: DNS send failed: %v", p.Name, err)
			continue
		}
		buf := make([]byte, 65535)
		n, err := conn.Read(buf)
		elapsed := time.Since(previous)
		if ctx.Err() != nil {
			return message.Message{}, ctx.Err()
		}
		if err != nil {
			if netErr, ok := err.(net.Error); !ok || !netErr.Timeout() {
				logging.Printf("ashtray.smokeping.anotherdns", "WARNING", "probe %q: DNS receive failed: %v", p.Name, err)
			}
			continue
		}
		var response dnsmessage.Message
		if err := response.Unpack(buf[:n]); err != nil || !response.Header.Response || response.Header.ID != query.Header.ID ||
			(opts.Authoritative && !response.Header.Authoritative) || len(response.Answers) < opts.RequireAnswers ||
			(opts.RequireNoError && response.Header.RCode != dnsmessage.RCodeSuccess) ||
			(opts.RequireNXDomain && response.Header.RCode != dnsmessage.RCodeNameError) {
			continue
		}
		values = append(values, float64(elapsed)/float64(time.Millisecond))
	}
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

// Run repeatedly measures and emits AnotherDNS results.
func (p AnotherDNSProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	return probe.RunTimed(ctx, p.Interval, p.Once, emit)
}
