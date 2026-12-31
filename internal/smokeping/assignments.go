package smokeping

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// SenderAssignment identifies one receiver-approved target and its RRD schema.
type SenderAssignment struct {
	Path   string             `json:"path"`
	Pings  int                `json:"pings"`
	Config *SenderProbeConfig `json:"config,omitempty"`
}

// SenderTraceroutePingConfig contains non-executable target settings.
type SenderTraceroutePingConfig struct {
	DestHost       string
	MinTTL, MaxTTL int
	Wait           float64
}

// SenderEchoPingConfig omits HTTP URLs and plugin settings.
type SenderEchoPingConfig struct {
	Timeout, WaitTime, Size, Fill, Priority, TOS, IPVersion string
	UDP                                                     bool
}

// SenderWebProxyFilterConfig excludes the compiled regular expression.
type SenderWebProxyFilterConfig struct {
	DenyREText           string
	MoreHosts            []string
	Timeout, MinInterval time.Duration
	UserAgent            string
	MaxSize              int64
}

// SenderSendEmailConfig contains mail probe settings, not SMTP credentials.
type SenderSendEmailConfig struct {
	Options SendEmailOptions
	Port    int
}

// SenderProbeConfig contains supported non-executable probe settings.
type SenderProbeConfig struct {
	Host, Probe, Offset, Protocol, SourceAddress, Interface, TOS, FWMark string
	Step, MinIntervalMillis, PacketSize                                  int
	HostIntervalMillis, TimeoutMillis                                    *int
	ProcessTimeout                                                       time.Duration
	BlazeMode, UseStdout                                                 bool
	DNSLookup, DNSServer                                                 string
	DNSTransport                                                         string `json:",omitempty"`
	DNSTimeout                                                           time.Duration
	DNSRequireNoError                                                    bool
	DNSRequireAnswers                                                    int
	TCPPort                                                              int                         `json:",omitempty"`
	NFSTCP                                                               bool                        `json:",omitempty"`
	TraceroutePing                                                       *SenderTraceroutePingConfig `json:",omitempty"`
	IRTT                                                                 *IRTTOptions                `json:",omitempty"`
	Qstat                                                                *QstatOptions               `json:",omitempty"`
	SipSak                                                               *SipSakOptions              `json:",omitempty"`
	EchoPing                                                             *SenderEchoPingConfig       `json:",omitempty"`
	WebProxyFilter                                                       *SenderWebProxyFilterConfig `json:",omitempty"`
	SendEmail                                                            *SenderSendEmailConfig      `json:",omitempty"`
	AnotherDNS                                                           *AnotherDNSOptions
	AnotherSSH                                                           *AnotherSSHOptions
	SSH                                                                  *SSHOptions
}

type assignmentRequest struct {
	Sender string `json:"sender"`
	Nonce  string `json:"nonce"`
	MAC    string `json:"mac"`
}

type assignmentResponse struct {
	Version int                `json:"version"`
	Sender  string             `json:"sender"`
	Nonce   string             `json:"nonce"`
	Targets []SenderAssignment `json:"targets"`
}

func assignmentMAC(secret []byte, domain string, data []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(domain))
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}

func (m *Master) serveAssignments(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	var request assignmentRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		http.Error(w, "invalid assignment request", http.StatusBadRequest)
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		http.Error(w, "invalid assignment request", http.StatusBadRequest)
		return
	}
	nonce, err := hex.DecodeString(request.Nonce)
	if err != nil || len(nonce) != 32 || !safeName.MatchString(request.Sender) {
		http.Error(w, "invalid assignment request", http.StatusBadRequest)
		return
	}
	if m.senders != nil {
		m = m.senders[request.Sender]
	}
	if m == nil || request.Sender != m.name {
		http.Error(w, "authentication failed", http.StatusUnauthorized)
		return
	}
	signature, err := hex.DecodeString(request.MAC)
	expected := assignmentMAC(m.secret, "ashtray-assignments-request-v1\x00", []byte(request.Sender+"\x00"+request.Nonce))
	if err != nil || !hmac.Equal(signature, expected) {
		http.Error(w, "authentication failed", http.StatusUnauthorized)
		return
	}
	response := assignmentResponse{Version: 1, Sender: m.name, Nonce: request.Nonce}
	for path, pings := range m.pings {
		response.Targets = append(response.Targets, SenderAssignment{Path: path, Pings: pings, Config: m.probeConfigs[path]})
	}
	sort.Slice(response.Targets, func(i, j int) bool { return response.Targets[i].Path < response.Targets[j].Path })
	data, err := json.Marshal(response)
	if err != nil {
		http.Error(w, "assignment encoding failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Ashtray-MAC", hex.EncodeToString(assignmentMAC(m.secret, "ashtray-assignments-response-v1\x00", data)))
	_, _ = w.Write(data)
}

// FetchSenderAssignments retrieves a receiver's target allowlist over verified HTTPS.
func FetchSenderAssignments(ctx context.Context, masterURL, sender, secretFile string) ([]SenderAssignment, error) {
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	return fetchSenderAssignments(ctx, client, masterURL, sender, secretFile)
}

func fetchSenderAssignments(ctx context.Context, client *http.Client, masterURL, sender, secretFile string) ([]SenderAssignment, error) {
	endpoint, err := url.Parse(masterURL)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.Fragment != "" || !strings.HasSuffix(endpoint.Path, "/smokeping") || !safeName.MatchString(sender) {
		return nil, errors.New("automatic sender assignments require an HTTPS master URL ending in /smokeping")
	}
	secret, err := readSlaveSecret(secretFile)
	if err != nil {
		return nil, err
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, fmt.Errorf("generate assignment nonce: %w", err)
	}
	nonceText := hex.EncodeToString(nonce[:])
	request := assignmentRequest{Sender: sender, Nonce: nonceText}
	request.MAC = hex.EncodeToString(assignmentMAC(secret, "ashtray-assignments-request-v1\x00", []byte(sender+"\x00"+nonceText)))
	body, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("encode assignment request: %w", err)
	}
	endpoint.Path += "/assignments"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create assignment request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch sender assignments: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch sender assignments: HTTP %d", response.StatusCode)
	}
	const maxResponse = 1 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse {
		return nil, errors.New("invalid or oversized sender assignments response")
	}
	signature, err := hex.DecodeString(response.Header.Get("X-Ashtray-MAC"))
	if err != nil || !hmac.Equal(signature, assignmentMAC(secret, "ashtray-assignments-response-v1\x00", data)) {
		return nil, errors.New("sender assignments response authentication failed")
	}
	var result assignmentResponse
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return nil, errors.New("invalid sender assignments response")
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("invalid sender assignments response")
	}
	if result.Version != 1 || result.Sender != sender || result.Nonce != nonceText || len(result.Targets) == 0 || len(result.Targets) > 1000 {
		return nil, errors.New("invalid sender assignments response")
	}
	seen := make(map[string]bool, len(result.Targets))
	for _, target := range result.Targets {
		if !validSlavePath(target.Path) || target.Pings < 1 || target.Pings > 1000 || seen[target.Path] {
			return nil, errors.New("invalid sender target assignment")
		}
		seen[target.Path] = true
	}
	return result.Targets, nil
}
