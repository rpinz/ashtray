package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// TimingTarget is local operator configuration, never a request parameter.
// Named hosts require an explicit set of permitted DNS answers.
type TimingTarget struct {
	ID        string   `json:"id"`
	Host      string   `json:"host"`
	Port      int      `json:"port"`
	TLS       bool     `json:"tls"`
	Addresses []string `json:"addresses"`
}

type timingTarget struct {
	TimingTarget
	allowed map[netip.Addr]bool
	literal netip.Addr
}

type TimingDiagnostics struct {
	targets map[string]timingTarget
	ids     []string
	token   string
	slots   chan struct{}
	lookup  func(context.Context, string, string) ([]netip.Addr, error)
	roots   *x509.CertPool
}

type timingPhase struct {
	Status string
	MS     float64
	Timed  bool
}

type timingResult struct {
	ID, Host, Address string
	Port              int
	DNS, TCP, TLS     timingPhase
	Error             string
}

var timingID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func timingHostValid(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func timingAddress(raw string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(raw)
	if err != nil || addr.Zone() != "" {
		return netip.Addr{}, false
	}
	addr = addr.Unmap()
	return addr, addr.IsValid() && (addr.IsGlobalUnicast() || addr.IsLoopback()) && !addr.IsLinkLocalUnicast()
}

// NewTimingDiagnostics validates an operator-owned allowlist without network IO.
func NewTimingDiagnostics(targets []TimingTarget) (*TimingDiagnostics, error) {
	if len(targets) < 1 || len(targets) > 64 {
		return nil, errors.New("timing diagnostics require 1 to 64 targets")
	}
	m := &TimingDiagnostics{targets: make(map[string]timingTarget), slots: make(chan struct{}, 2), lookup: net.DefaultResolver.LookupNetIP}
	for _, input := range targets {
		if !timingID.MatchString(input.ID) || input.Port < 1 || input.Port > 65535 ||
			len(input.Addresses) > 16 {
			return nil, errors.New("invalid timing target")
		}
		if _, exists := m.targets[input.ID]; exists {
			return nil, errors.New("duplicate timing target ID")
		}
		target := timingTarget{TimingTarget: input, allowed: make(map[netip.Addr]bool)}
		if addr, ok := timingAddress(input.Host); ok {
			if len(input.Addresses) != 0 {
				return nil, errors.New("literal timing target must not specify addresses")
			}
			target.literal = addr
		} else {
			if _, err := netip.ParseAddr(input.Host); err == nil {
				return nil, errors.New("invalid timing target address")
			}
			if !timingHostValid(input.Host) || len(input.Addresses) == 0 {
				return nil, errors.New("named timing target requires permitted addresses")
			}
			for _, raw := range input.Addresses {
				addr, ok := timingAddress(raw)
				if !ok {
					return nil, errors.New("invalid permitted timing address")
				}
				target.allowed[addr] = true
			}
		}
		target.Addresses = nil
		m.targets[input.ID] = target
		m.ids = append(m.ids, input.ID)
	}
	sort.Strings(m.ids)
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	m.token = hex.EncodeToString(token[:])
	return m, nil
}

func elapsedMS(start time.Time) float64 {
	return float64(time.Since(start)) / float64(time.Millisecond)
}

func (m *TimingDiagnostics) measure(ctx context.Context, target timingTarget) timingResult {
	r := timingResult{ID: target.ID, Host: target.Host, Port: target.Port,
		DNS: timingPhase{Status: "not run"}, TCP: timingPhase{Status: "not run"},
		TLS: timingPhase{Status: "not requested"}}
	if target.TLS {
		r.TLS.Status = "not run"
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addr := target.literal
	if addr.IsValid() {
		r.DNS.Status = "not needed (literal address)"
	} else {
		start := time.Now()
		addrs, err := m.lookup(ctx, "ip", target.Host)
		if err != nil || ctx.Err() != nil {
			r.DNS.Status, r.Error = "failed", "DNS lookup failed or timed out"
			return r
		}
		r.DNS = timingPhase{Status: "complete", MS: elapsedMS(start), Timed: true}
		for _, candidate := range addrs {
			candidate = candidate.Unmap()
			if target.allowed[candidate] {
				addr = candidate
				break
			}
		}
		if !addr.IsValid() {
			r.Error = "DNS returned no permitted address; no connection was attempted"
			return r
		}
	}
	r.Address = addr.String()
	start := time.Now()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(addr.String(), strconv.Itoa(target.Port)))
	if err != nil {
		r.TCP.Status, r.Error = "failed", "TCP connection failed or timed out"
		return r
	}
	defer conn.Close()
	r.TCP = timingPhase{Status: "complete", MS: elapsedMS(start), Timed: true}
	if !target.TLS {
		return r
	}
	client := tls.Client(conn, &tls.Config{ServerName: target.Host, MinVersion: tls.VersionTLS12, RootCAs: m.roots})
	start = time.Now()
	if err := client.HandshakeContext(ctx); err != nil {
		r.TLS.Status, r.Error = "failed", "TLS handshake or certificate verification failed or timed out"
		return r
	}
	r.TLS = timingPhase{Status: "complete (verified)", MS: elapsedMS(start), Timed: true}
	return r
}

// Handler serves only an authenticated dashboard's on-demand diagnostic page.
// The caller must wrap the returned handler in DashboardAuth.Protect.
func (m *TimingDiagnostics) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/diagnostics/timing" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; "+ViewScriptPolicy()+"; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		var result *timingResult
		switch r.Method {
		case http.MethodGet:
		case http.MethodPost:
			r.Body = http.MaxBytesReader(w, r.Body, 4096)
			if err := r.ParseForm(); err != nil {
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			token := r.PostForm.Get("token")
			if len(token) != len(m.token) || subtle.ConstantTimeCompare([]byte(token), []byte(m.token)) != 1 {
				http.Error(w, "invalid request token", http.StatusForbidden)
				return
			}
			target, ok := m.targets[r.PostForm.Get("target")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			select {
			case m.slots <- struct{}{}:
				defer func() { <-m.slots }()
			default:
				http.Error(w, "diagnostic capacity reached", http.StatusTooManyRequests)
				return
			}
			measured := m.measure(r.Context(), target)
			if r.Context().Err() != nil {
				return
			}
			result = &measured
		default:
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = templates.ExecuteTemplate(w, "timing-diagnostic.html", struct {
			IDs    []string
			Token  string
			Result *timingResult
		}{m.ids, m.token, result})
	})
}
