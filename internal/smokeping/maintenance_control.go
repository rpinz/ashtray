package smokeping

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"
)

const maintenanceControlLimit = 4096

type maintenanceControlMessage struct {
	Version    int    `json:"version"`
	Action     string `json:"action"`
	Sender     string `json:"sender"`
	Target     string `json:"target"`
	Host       string `json:"host,omitempty"`
	Window     string `json:"window"`
	Generation uint64 `json:"generation"`
	Start      string `json:"start"`
	End        string `json:"end"`
	Nonce      string `json:"nonce"`
}

func maintenanceControlMAC(secret []byte, domain string, data []byte) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(domain))
	_, _ = mac.Write(data)
	return hex.EncodeToString(mac.Sum(nil))
}

func maintenanceControlAuthentic(secret []byte, domain string, data []byte, signature string) bool {
	raw, err := hex.DecodeString(signature)
	if err != nil || len(raw) != sha256.Size {
		return false
	}
	expected, _ := hex.DecodeString(maintenanceControlMAC(secret, domain, data))
	return hmac.Equal(raw, expected)
}

func maintenanceControlDecode(data []byte) (maintenanceControlMessage, error) {
	var msg maintenanceControlMessage
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&msg); err != nil || decoder.Decode(new(any)) != io.EOF {
		return msg, errors.New("invalid maintenance control message")
	}
	canonical, err := json.Marshal(msg)
	if err != nil || !bytes.Equal(canonical, data) {
		return msg, errors.New("noncanonical maintenance control message")
	}
	nonce, err := hex.DecodeString(msg.Nonce)
	if err != nil || len(nonce) != 32 || hex.EncodeToString(nonce) != msg.Nonce ||
		msg.Version != 1 || (msg.Action != "begin" && msg.Action != "ack" && msg.Action != "ready") {
		return msg, errors.New("invalid maintenance control identity")
	}
	return msg, nil
}

func maintenanceControlMatches(msg maintenanceControlMessage, cfg ReceiverMaintenanceBarrierConfig) bool {
	return msg.Sender == cfg.Sender && msg.Target == cfg.Target && msg.Host == cfg.Host && msg.Window == cfg.Window &&
		msg.Generation == cfg.Generation && msg.Start == cfg.Start.UTC().Format(time.RFC3339Nano) &&
		msg.End == cfg.End.UTC().Format(time.RFC3339Nano)
}

// NewReceiverMaintenanceControlHandler exposes the begin/ack portions of the
// authenticated single-window barrier protocol. Standalone callers must bind
// it to their journal before enabling sender-side pause.
func NewReceiverMaintenanceControlHandler(barrier *ReceiverMaintenanceBarrier, secret []byte,
	reset func(ReceiverMaintenanceBarrierConfig) error) (http.Handler, error) {
	return newReceiverMaintenanceControlHandler(barrier, secret, reset, nil)
}

func newReceiverMaintenanceControlHandler(barrier *ReceiverMaintenanceBarrier, secret []byte,
	reset, resume func(ReceiverMaintenanceBarrierConfig) error) (http.Handler, error) {
	if barrier == nil || len(secret) < 32 || len(secret) > 4096 || reset == nil {
		return nil, errors.New("maintenance control requires a barrier, reset and 32-4096 byte secret")
	}
	key := append([]byte(nil), secret...)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/smokeping/maintenance" || r.URL.RawQuery != "" ||
			r.TLS == nil || r.Header.Get("Content-Type") != "application/json" ||
			len(r.Header.Values("X-Ashtray-Maintenance-MAC")) != 1 {
			http.Error(w, "invalid maintenance request", http.StatusBadRequest)
			return
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, maintenanceControlLimit+1))
		if err != nil || len(data) > maintenanceControlLimit ||
			!maintenanceControlAuthentic(key, "ashtray-maintenance-request-v1\x00", data, r.Header.Get("X-Ashtray-Maintenance-MAC")) {
			http.Error(w, "invalid maintenance request", http.StatusUnauthorized)
			return
		}
		msg, err := maintenanceControlDecode(data)
		if err != nil || !maintenanceControlMatches(msg, barrier.config) {
			http.Error(w, "invalid maintenance request", http.StatusUnauthorized)
			return
		}
		now := time.Now()
		if msg.Action == "begin" {
			err = barrier.Begin(now, reset)
		} else if msg.Action == "ack" {
			err = barrier.Acknowledge(now, msg.Generation)
		} else {
			err = barrier.Resume(now, resume)
		}
		if err != nil {
			http.Error(w, "maintenance barrier unavailable", http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Ashtray-Maintenance-MAC", maintenanceControlMAC(key, "ashtray-maintenance-response-v1\x00", data))
		_, _ = w.Write(data)
	}), nil
}

// SendMaintenanceControl verifies a nonce-bound response over HTTPS. The
// caller must persist a verified begin response before sending an ack.
func SendMaintenanceControl(ctx context.Context, roots *x509.CertPool, endpoint string,
	cfg ReceiverMaintenanceBarrierConfig, secret []byte, action string) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "/smokeping/maintenance" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		len(secret) < 32 || len(secret) > 4096 || (action != "begin" && action != "ack" && action != "ready") {
		return errors.New("invalid maintenance control endpoint or identity")
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	msg := maintenanceControlMessage{Version: 1, Action: action, Sender: cfg.Sender, Target: cfg.Target, Host: cfg.Host,
		Window: cfg.Window, Generation: cfg.Generation, Start: cfg.Start.UTC().Format(time.RFC3339Nano),
		End: cfg.End.UTC().Format(time.RFC3339Nano), Nonce: hex.EncodeToString(nonce[:])}
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Ashtray-Maintenance-MAC", maintenanceControlMAC(secret, "ashtray-maintenance-request-v1\x00", data))
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(resp.Body, maintenanceControlLimit+1))
	if err != nil || len(reply) > maintenanceControlLimit || resp.StatusCode != http.StatusOK ||
		resp.Header.Get("Content-Type") != "application/json" ||
		len(resp.Header.Values("X-Ashtray-Maintenance-MAC")) != 1 || !bytes.Equal(data, reply) ||
		!maintenanceControlAuthentic(secret, "ashtray-maintenance-response-v1\x00", reply, resp.Header.Get("X-Ashtray-Maintenance-MAC")) {
		return errors.New("maintenance control acknowledgement invalid")
	}
	return nil
}
