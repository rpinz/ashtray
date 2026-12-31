package smokeping

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func dnsTestResponse(t *testing.T, queryWire []byte) []byte {
	t.Helper()
	var query dnsmessage.Message
	if err := query.Unpack(queryWire); err != nil {
		t.Fatal(err)
	}
	response := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: query.Header.ID, Response: true, RecursionDesired: true},
		Questions: query.Questions,
	}
	wire, err := response.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

func TestEncryptedDNSConfig(t *testing.T) {
	base := strings.Replace(minimalConfig,
		"+ FPing\nbinary = /usr/bin/fping", "+ DNS\n", 1)
	base = strings.Replace(base, "probe = FPing", "probe = DNS", 1)
	base = strings.Replace(base, "++ router\nhost = router.example.net\nmenu",
		"++ router\nhost = router.example.net\nlookup = www.example.net\nmenu", 1)
	dot := strings.Replace(base, "probe = DNS", "probe = DNS\nserver = 192.0.2.53\ntransport = dot\ntls_server_name = resolver.example\nrecordtype = AAAA", 1)
	cfg, err := Parse(strings.NewReader(dot))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range cfg.Targets {
		if target.DNSTransport != "dot" || target.DNSPort != 853 || target.DNSRecordType != "AAAA" ||
			target.Server != "192.0.2.53" || target.DNSTLSServerName != "resolver.example" || target.DNSTimeout <= 0 {
			t.Fatalf("unexpected DNS-over-TLS target: %+v", target)
		}
	}
	doh := strings.Replace(base, "probe = DNS",
		"probe = DNS\ntransport = doh\nendpoint = https://resolver.example/dns-query\nrecordtype = MX", 1)
	cfg, err = Parse(strings.NewReader(doh))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Targets[0].DNSTransport != "doh" || cfg.Targets[0].DNSEndpoint != "https://resolver.example/dns-query" ||
		cfg.Targets[0].Server != "" || cfg.Targets[0].DNSRecordType != "MX" {
		t.Fatalf("unexpected DNS-over-HTTPS target: %+v", cfg.Targets[0])
	}
	for i, invalid := range []string{
		strings.Replace(dot, "transport = dot", "transport = doh", 1),
		strings.Replace(doh, "https://resolver.example/dns-query", "http://resolver.example/dns-query", 1),
		strings.Replace(doh, "recordtype = MX", "recordtype = BAD", 1),
		strings.Replace(dot, "server = 192.0.2.53\n", "", 1),
		strings.Replace(doh, "transport = doh\n", "", 1),
		strings.Replace(doh, "endpoint = https://resolver.example/dns-query\n", "endpoint = https://user:pass@resolver.example/dns-query\n", 1),
		strings.Replace(doh, "recordtype = MX", "recordtype = MX\ntls_server_name = other.example", 1),
	} {
		if _, err := Parse(strings.NewReader(invalid)); err == nil {
			t.Errorf("accepted invalid encrypted DNS configuration %d:\n%s", i, invalid)
		}
	}
	legacyNoBinary := strings.Replace(base, "+ DNS\n", "+ DNS\n", 1)
	if _, err := Parse(strings.NewReader(legacyNoBinary)); err == nil {
		t.Fatal("accepted unencrypted DNS without a dig binary")
	}
}

func TestDNSWireValidation(t *testing.T) {
	wire, query, err := encryptedDNSQuery("example.test", "A")
	if err != nil {
		t.Fatal(err)
	}
	response := dnsTestResponse(t, wire)
	if err := validateEncryptedDNSResponse(response, query, 0, true); err != nil {
		t.Fatalf("valid response rejected: %v", err)
	}
	for name, invalid := range map[string][]byte{
		"truncated": append([]byte(nil), response[:len(response)-1]...),
		"not response": func() []byte {
			m := dnsmessage.Message{Header: dnsmessage.Header{ID: query.Header.ID}, Questions: query.Questions}
			b, _ := m.Pack()
			return b
		}(),
		"wrong id": func() []byte {
			m := dnsmessage.Message{Header: dnsmessage.Header{ID: query.Header.ID + 1, Response: true}, Questions: query.Questions}
			b, _ := m.Pack()
			return b
		}(),
	} {
		if err := validateEncryptedDNSResponse(invalid, query, 0, false); err == nil {
			t.Errorf("accepted %s DNS response", name)
		}
	}
}

func TestDoHWireExchangeAndBounds(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/dns-message" ||
			r.Header.Get("Accept") != "application/dns-message" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		query, err := io.ReadAll(io.LimitReader(r.Body, maxDNSWireMessage+1))
		if err != nil || len(query) > maxDNSWireMessage {
			http.Error(w, "invalid query", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(dnsTestResponse(t, query))
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}}
	query, _, err := encryptedDNSQuery("example.test", "TXT")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	response, err := exchangeDoH(ctx, client, server.URL, query)
	if err != nil {
		t.Fatal(err)
	}
	if len(response) == 0 {
		t.Fatal("empty DoH response")
	}
	client.CloseIdleConnections()

	oversized := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(make([]byte, maxDNSWireMessage+1))
	}))
	defer oversized.Close()
	roots = x509.NewCertPool()
	roots.AddCert(oversized.Certificate())
	client = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}}
	if _, err := exchangeDoH(ctx, client, oversized.URL, query); err == nil || !strings.Contains(err.Error(), "wire limit") {
		t.Fatalf("oversized DoH response error = %v", err)
	}
	client.CloseIdleConnections()
}

func TestDoTWireExchange(t *testing.T) {
	certServer := httptest.NewTLSServer(http.NotFoundHandler())
	certificate := certServer.TLS.Certificates[0]
	leaf := certServer.Certificate()
	certServer.Close()
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	serverName := "localhost"
	if len(leaf.DNSNames) > 0 {
		serverName = leaf.DNSNames[0]
	}
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	serverErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.Close()
		var prefix [2]byte
		if _, err := io.ReadFull(conn, prefix[:]); err != nil {
			serverErr <- err
			return
		}
		query := make([]byte, int(binary.BigEndian.Uint16(prefix[:])))
		if _, err := io.ReadFull(conn, query); err != nil {
			serverErr <- err
			return
		}
		response := dnsTestResponse(t, query)
		binary.BigEndian.PutUint16(prefix[:], uint16(len(response)))
		if _, err := conn.Write(append(prefix[:], response...)); err != nil {
			serverErr <- err
			return
		}
		serverErr <- nil
	}()

	rawConn, err := (&net.Dialer{Timeout: time.Second}).Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	conn := tls.Client(rawConn, &tls.Config{RootCAs: roots, ServerName: serverName, MinVersion: tls.VersionTLS12})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := conn.HandshakeContext(ctx); err != nil {
		t.Fatal(err)
	}
	query, parsed, err := encryptedDNSQuery("example.test", "A")
	if err != nil {
		t.Fatal(err)
	}
	response, err := exchangeDoT(ctx, conn, query)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateEncryptedDNSResponse(response, parsed, 0, true); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if err := <-serverErr; err != nil {
		t.Fatal(err)
	}
}

func TestDoTRejectsTLSNameMismatch(t *testing.T) {
	certServer := httptest.NewTLSServer(http.NotFoundHandler())
	certificate := certServer.TLS.Certificates[0]
	leaf := certServer.Certificate()
	certServer.Close()
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	expectedName := "localhost"
	if len(leaf.DNSNames) > 0 {
		expectedName = leaf.DNSNames[0]
	}
	if expectedName == "wrong.invalid" {
		t.Fatal("test certificate unexpectedly matches mismatch name")
	}
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	serverResult := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverResult <- err
			return
		}
		defer conn.Close()
		serverResult <- conn.(*tls.Conn).Handshake()
	}()
	rawConn, err := (&net.Dialer{Timeout: time.Second}).Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	client := tls.Client(rawConn, &tls.Config{RootCAs: roots, ServerName: "wrong.invalid", MinVersion: tls.VersionTLS12})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err = client.HandshakeContext(ctx)
	_ = client.Close()
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("TLS hostname mismatch was accepted: %v (certificate name %q)", err, expectedName)
	}
	if err := <-serverResult; err == nil {
		t.Fatal("server handshake unexpectedly succeeded after client rejected its certificate")
	}
}

func TestDNSOverTLSRejectsUntrustedCertificate(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	host, portText, err := net.SplitHostPort(strings.TrimPrefix(server.URL, "https://"))
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	p := DNSProbe{
		Name: "dns", Host: "example.test", Lookup: "example.test", Server: host,
		Transport: "dot", Port: port, Count: 1, Interval: time.Second, Timeout: time.Second,
	}
	msg, err := p.Once(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if msg.Data[0]["loss"] != float64(1) {
		t.Fatalf("untrusted resolver certificate was accepted: %+v", msg)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected cancellation: %v", err)
	}
}

func TestDNSOverTLSOnceEndToEnd(t *testing.T) {
	if mode := os.Getenv("ASHTRAY_TEST_DOT_MODE"); mode != "" {
		port, err := strconv.Atoi(os.Getenv("ASHTRAY_TEST_DOT_PORT"))
		if err != nil {
			t.Fatal(err)
		}
		count := 1
		if mode == "success" {
			count = 2
		}
		p := DNSProbe{
			Name: "dns", Host: "target.example", Lookup: "example.test", Server: "127.0.0.1",
			TLSServerName: os.Getenv("ASHTRAY_TEST_DOT_NAME"), Transport: "dot", Port: port,
			RecordType: "AAAA", RequireNoError: true, RequireAnswers: 1,
			Count: count, Interval: time.Second, Timeout: 3 * time.Second,
		}
		if mode == "timeout" {
			p.Timeout = 200 * time.Millisecond
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		if mode == "cancel" {
			control := os.NewFile(4, "fixture control")
			defer control.Close()
			go func() {
				var signal [1]byte
				if _, err := io.ReadFull(control, signal[:]); err == nil {
					cancel()
				}
			}()
		}
		start := time.Now()
		msg, err := p.Once(ctx)
		if mode == "cancel" {
			if !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
				t.Fatalf("DoT cancellation: result=%+v error=%v duration=%s", msg, err, time.Since(start))
			}
			return
		}
		if err != nil || len(msg.Data) != 1 {
			t.Fatalf("DoT result=%+v error=%v", msg, err)
		}
		wantLoss := float64(1)
		if mode == "success" {
			wantLoss = 0
		}
		row := msg.Data[0]
		if msg.Type != "fping" || msg.Source != "dns" || row["host"] != "target.example" ||
			row["cnt"] != count || row["loss"] != wantLoss {
			t.Fatalf("unexpected DoT sample: %+v", msg)
		}
		values, ok := row["data"].([]float64)
		if !ok || (mode == "success" && (len(values) != count || values[0] < 0 || values[1] < 0)) ||
			(mode != "success" && len(values) != 0) {
			t.Fatalf("unexpected DoT sample values: %#v", row["data"])
		}
		if mode == "timeout" && time.Since(start) > 2*time.Second {
			t.Fatalf("DoT attempt timeout took %s", time.Since(start))
		}
		return
	}
	if runtime.GOOS != "linux" {
		t.Skip("trusted fixture uses Linux procfs to supply an isolated CA")
	}
	for _, mode := range []string{"success", "wrong-id", "rcode", "short-frame", "timeout", "cancel"} {
		t.Run(mode, func(t *testing.T) { runDoTOnceFixture(t, mode) })
	}
}

func runDoTOnceFixture(t *testing.T, mode string) {
	t.Helper()
	certServer := httptest.NewTLSServer(http.NotFoundHandler())
	certificate, leaf := certServer.TLS.Certificates[0], certServer.Certificate()
	certServer.Close()
	if len(leaf.DNSNames) == 0 {
		t.Fatal("fixture certificate has no DNS name")
	}
	serverName := leaf.DNSNames[0]
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ca, caWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer ca.Close()
	if err := pem.Encode(caWriter, &pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw}); err != nil {
		caWriter.Close()
		t.Fatal(err)
	}
	if err := caWriter.Close(); err != nil {
		t.Fatal(err)
	}
	control, signal, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	defer signal.Close()
	serverResult := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverResult <- err
			return
		}
		defer conn.Close()
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			serverResult <- err
			return
		}
		tlsConn := conn.(*tls.Conn)
		if err := tlsConn.Handshake(); err != nil {
			serverResult <- err
			return
		}
		if tlsConn.ConnectionState().ServerName != serverName {
			serverResult <- fmt.Errorf("incorrect TLS server name")
			return
		}
		count := 1
		if mode == "success" {
			count = 2
		}
		for i := 0; i < count; i++ {
			var prefix [2]byte
			if _, err := io.ReadFull(conn, prefix[:]); err != nil {
				serverResult <- err
				return
			}
			wire := make([]byte, int(binary.BigEndian.Uint16(prefix[:])))
			if _, err := io.ReadFull(conn, wire); err != nil {
				serverResult <- err
				return
			}
			var query dnsmessage.Message
			if err := query.Unpack(wire); err != nil || len(query.Questions) != 1 ||
				query.Questions[0].Name.String() != "example.test." || query.Questions[0].Type != dnsmessage.TypeAAAA ||
				query.Questions[0].Class != dnsmessage.ClassINET || query.Header.Response {
				serverResult <- fmt.Errorf("invalid framed DNS query")
				return
			}
			if mode == "cancel" || mode == "timeout" {
				if mode == "cancel" {
					if _, err := signal.Write([]byte{1}); err != nil {
						serverResult <- err
						return
					}
				}
				var buf [1]byte
				_, err := conn.Read(buf[:])
				if err == nil {
					serverResult <- errors.New("expected client to close DoT connection")
				} else if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
					serverResult <- fmt.Errorf("client did not close DoT connection: %w", err)
				} else {
					serverResult <- nil
				}
				return
			}
			response := dnsmessage.Message{
				Header:    dnsmessage.Header{ID: query.Header.ID, Response: true},
				Questions: query.Questions,
				Answers: []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: query.Questions[0].Name, Type: dnsmessage.TypeAAAA, Class: dnsmessage.ClassINET, TTL: 60},
					Body:   &dnsmessage.AAAAResource{AAAA: [16]byte{0x20, 1, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}},
				}},
			}
			if mode == "wrong-id" {
				response.Header.ID++
			} else if mode == "rcode" {
				response.Header.RCode = dnsmessage.RCodeRefused
			}
			wire, err = response.Pack()
			if err != nil {
				serverResult <- err
				return
			}
			binary.BigEndian.PutUint16(prefix[:], uint16(len(wire)))
			if mode == "short-frame" {
				wire = wire[:3]
			}
			if _, err := conn.Write(append(prefix[:], wire...)); err != nil {
				serverResult <- err
				return
			}
		}
		serverResult <- nil
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDNSOverTLSOnceEndToEnd$")
	cmd.ExtraFiles = []*os.File{ca, control}
	cmd.Env = append(os.Environ(),
		"ASHTRAY_TEST_DOT_MODE="+mode, "ASHTRAY_TEST_DOT_NAME="+serverName,
		"ASHTRAY_TEST_DOT_PORT="+strconv.Itoa(listener.Addr().(*net.TCPAddr).Port), "SSL_CERT_FILE=/proc/self/fd/3")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("DoT %s subprocess: %v: %s", mode, err, output)
	}
	select {
	case err := <-serverResult:
		if err != nil {
			t.Fatalf("DoT fixture: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("DoT fixture did not finish")
	}
}

func TestDNSOverTLSCancelDuringHandshake(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	p := DNSProbe{
		Name: "dns", Host: "target.example", Lookup: "example.test",
		Server: "127.0.0.1", Transport: "dot", Port: listener.Addr().(*net.TCPAddr).Port,
		Count: 1, Interval: time.Second, Timeout: 3 * time.Second,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := p.Once(ctx)
		result <- err
	}()
	select {
	case conn := <-accepted:
		defer conn.Close()
		cancel()
	case <-time.After(2 * time.Second):
		t.Fatal("DoT connection not accepted")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("DoT handshake cancellation error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("DoT handshake did not cancel promptly")
	}
}

func TestDNSOverHTTPSOnceRejectsUntrustedCertificateAndRedactsLogs(t *testing.T) {
	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()

	var logs bytes.Buffer
	writer := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(writer)
	p := DNSProbe{
		Name: "dns", Host: "target.example", Lookup: "private-query.example",
		Transport: "doh", Endpoint: server.URL + "/secret-path?token=private%2Dtoken",
		Count: 1, Interval: time.Second, Timeout: time.Second,
	}
	msg, err := p.Once(context.Background())
	if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(1) {
		t.Fatalf("untrusted DoH response = %+v, error = %v", msg, err)
	}
	if !strings.Contains(logs.String(), "doh attempt 1 request or response failed") {
		t.Fatalf("missing redacted failure diagnostic: %s", logs.String())
	}
	for _, secret := range []string{"secret-path", "private", server.URL, "127.0.0.1"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("DoH log exposed endpoint or query %q: %s", secret, logs.String())
		}
	}
}

func TestDNSOverHTTPSOnceTrusted(t *testing.T) {
	if endpoint := os.Getenv("ASHTRAY_TEST_DOH_URL"); endpoint != "" {
		p := DNSProbe{
			Name: "dns", Host: "target.example", Lookup: "example.test",
			Transport: "doh", Endpoint: endpoint, RecordType: "AAAA",
			Count: 1, Interval: time.Second, Timeout: 3 * time.Second,
		}
		msg, err := p.Once(context.Background())
		if err != nil || len(msg.Data) != 1 || msg.Data[0]["loss"] != float64(0) {
			t.Fatalf("trusted DoH response = %+v, error = %v", msg, err)
		}
		return
	}
	if runtime.GOOS != "linux" {
		t.Skip("trusted fixture uses Linux procfs to supply an isolated CA")
	}
	result := make(chan error, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/dns-message" {
			result <- fmt.Errorf("unexpected DoH request")
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		wire, err := io.ReadAll(io.LimitReader(r.Body, maxDNSWireMessage+1))
		var query dnsmessage.Message
		if err != nil || query.Unpack(wire) != nil || len(query.Questions) != 1 ||
			query.Questions[0].Name.String() != "example.test." || query.Questions[0].Type != dnsmessage.TypeAAAA {
			result <- fmt.Errorf("invalid DNS question")
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		response := dnsmessage.Message{
			Header: dnsmessage.Header{ID: query.Header.ID, Response: true}, Questions: query.Questions,
		}
		wire, err = response.Pack()
		if err == nil {
			w.Header().Set("Content-Type", "application/dns-message")
			_, err = w.Write(wire)
		}
		result <- err
	}))
	defer server.Close()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := pem.Encode(writer, &pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}); err != nil {
		writer.Close()
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDNSOverHTTPSOnceTrusted$")
	cmd.ExtraFiles = []*os.File{reader}
	cmd.Env = append(os.Environ(), "ASHTRAY_TEST_DOH_URL="+server.URL+"/dns-query", "SSL_CERT_FILE=/proc/self/fd/3")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("trusted DoH subprocess: %v: %s", err, output)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatal("trusted DoH request did not reach fixture")
	}
}

func TestLegacyDNSOnceRejectsEmptyServer(t *testing.T) {
	p := DNSProbe{
		Name: "dns", Command: "dig", Host: "target.example", Lookup: "example.test",
		Count: 1, Interval: time.Second,
	}
	if _, err := p.Once(context.Background()); err == nil {
		t.Fatal("legacy DNS accepted an empty server")
	}
}

func TestDNSQuestionAndEndpointValidation(t *testing.T) {
	for _, invalid := range []struct {
		transport, server, endpoint, tlsName, recordType string
		port                                             int
	}{
		{"dot", "resolver.example", "", "", "", 0},
		{"dot", "resolver.example", "https://resolver.example/dns-query", "", "", 853},
		{"doh", "", "http://resolver.example/dns-query", "", "", 0},
		{"doh", "", "https://user:pass@resolver.example/dns-query", "", "", 0},
		{"dot", "resolver.example", "", "", "BOGUS", 853},
		{"doh", "", "https://resolver.example/dns-query", "resolver.example", "", 0},
	} {
		if err := validateEncryptedDNSOptions(invalid.transport, invalid.server, invalid.endpoint, invalid.tlsName, invalid.recordType, invalid.port); err == nil {
			t.Errorf("accepted invalid endpoint: %+v", invalid)
		}
	}
	if err := validateDNSQuestion(strings.Repeat("a", 64)+".example", "A"); err == nil {
		t.Fatal("accepted invalid DNS question name")
	}
}
