package smokeping

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// AlertWebhookConfig configures an HTTPS destination. URL query strings can
// contain credentials and must not be logged. Userinfo is not supported.
type AlertWebhookConfig struct {
	URL string
}

// AlertWebhookEvent is the JSON POST body. Histories are ordered oldest first;
// loss values are percentages and RTT values are milliseconds.
type AlertWebhookEvent struct {
	ID        string       `json:"id,omitempty"`
	Alert     string       `json:"alert"`
	State     string       `json:"state"` // raised, cleared, or active
	Target    string       `json:"target"`
	Host      string       `json:"host"`
	Sender    string       `json:"sender,omitempty"`
	Timestamp float64      `json:"timestamp"`
	Sequence  int64        `json:"sequence,omitempty"`
	Loss      []AlertValue `json:"loss"`
	RTT       []AlertValue `json:"rtt"`
	Comment   string       `json:"comment,omitempty"`
}

type alertWebhookJob struct {
	Index int
	Event AlertWebhookEvent
}

func validateAlertWebhooks(webhooks []AlertWebhookConfig) error {
	if len(webhooks) > 8 {
		return errors.New("too many alert webhooks")
	}
	seen := make(map[string]bool, len(webhooks))
	for _, webhook := range webhooks {
		u, err := url.Parse(webhook.URL)
		if len(webhook.URL) > 2048 || err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" ||
			u.User != nil || u.Fragment != "" || u.Opaque != "" ||
			strings.ContainsAny(webhook.URL, "\x00\r\n\t ") || seen[webhook.URL] {
			return errors.New("invalid alert webhook HTTPS endpoint")
		}
		seen[webhook.URL] = true
	}
	return nil
}

// ReadAlertWebhooks loads HTTPS endpoints from an owner-only file, one per line.
func ReadAlertWebhooks(path string) ([]AlertWebhookConfig, error) {
	data, err := readSecretFile(path, 8*(2048+2))
	if err != nil {
		return nil, fmt.Errorf("read alert webhook file: %w", err)
	}
	var webhooks []AlertWebhookConfig
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			return nil, errors.New("alert webhook file contains an empty endpoint")
		}
		webhooks = append(webhooks, AlertWebhookConfig{URL: line})
	}
	if err := validateAlertWebhooks(webhooks); err != nil {
		return nil, err
	}
	return webhooks, nil
}

// The transport is private rather than http.DefaultTransport, which callers can
// replace with one that disables certificate verification.
var alertWebhookTransport = &http.Transport{
	Proxy:                  http.ProxyFromEnvironment,
	MaxResponseHeaderBytes: 16 << 10,
}

func (o *AlertOutput) deliverWebhook(job *alertWebhookJob) error {
	if job.Index < 0 || job.Index >= len(o.config.Webhooks) {
		return errors.New("invalid alert webhook destination")
	}
	event := job.Event
	event.ID = ""
	body, err := json.Marshal(event)
	if err != nil {
		return errors.New("invalid alert webhook event")
	}
	hash := sha256.Sum256(body)
	event.ID = hex.EncodeToString(hash[:])
	body, err = json.Marshal(event)
	if err != nil {
		return errors.New("invalid alert webhook event")
	}
	req, err := http.NewRequestWithContext(o.ctx, http.MethodPost, o.config.Webhooks[job.Index].URL, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid alert webhook request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", event.ID)
	transport := o.webhookTransport
	if transport == nil {
		transport = alertWebhookTransport
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if o.config.Maintenance != nil && o.maintenanceSuppressed(o.maintenanceNow()) {
		return errMaintenanceDeliveryDeferred
	}
	response, err := client.Do(req)
	if err != nil {
		// net/http errors can contain the endpoint and its query credentials.
		return errors.New("alert webhook request failed")
	}
	_ = response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("alert webhook returned HTTP status %d", response.StatusCode)
	}
	return nil
}
