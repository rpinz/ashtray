package smokeping

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// FetchPerlSenderConfig performs protocol-2 bootstrap over verified HTTPS.
// The protocol does not bind responses to requests; callers must enforce
// their own generation and durable-queue policy before applying the result.
func FetchPerlSenderConfig(ctx context.Context, masterURL, sender, secretFile string) (PerlSenderConfiguration, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	return fetchPerlSenderConfig(ctx, client, masterURL, sender, secretFile)
}

func fetchPerlSenderConfig(ctx context.Context, client *http.Client, masterURL, sender, secretFile string) (PerlSenderConfiguration, error) {
	cfg, err := fetchPerlSenderUpdate(ctx, client, masterURL, sender, secretFile, 0)
	if err != nil {
		return PerlSenderConfiguration{}, err
	}
	if cfg == nil {
		return PerlSenderConfiguration{}, errors.New("Perl sender bootstrap did not return a configuration")
	}
	return *cfg, nil
}

// FetchPerlSenderConfigUpdate checks for a newer authenticated configuration
// without submitting or acknowledging any sample data. A nil result means
// that the master returned the protocol's unsigned no-change response.
func FetchPerlSenderConfigUpdate(ctx context.Context, masterURL, sender, secretFile string, generation int64) (*PerlSenderConfiguration, error) {
	if generation <= 0 {
		return nil, errors.New("invalid Perl sender configuration generation")
	}
	client := &http.Client{Timeout: 15 * time.Second}
	return fetchPerlSenderUpdate(ctx, client, masterURL, sender, secretFile, generation)
}

func fetchPerlSenderUpdate(ctx context.Context, client *http.Client, masterURL, sender, secretFile string, generation int64) (*PerlSenderConfiguration, error) {
	endpoint, err := url.Parse(masterURL)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" || !safeName.MatchString(sender) {
		return nil, errors.New("Perl sender configuration requires a verified HTTPS master URL and sender")
	}
	secret, err := readSlaveSecret(secretFile)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(md5.New, secret)
	key := hex.EncodeToString(mac.Sum(nil))
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, field := range [][2]string{{"slave", sender}, {"key", key}, {"protocol", "2"}, {"data", ""}, {"config_time", strconv.FormatInt(generation, 10)}} {
		if err := writer.WriteField(field[0], field[1]); err != nil {
			return nil, fmt.Errorf("encode Perl sender configuration request: %w", err)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("encode Perl sender configuration request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), &body)
	if err != nil {
		return nil, errors.New("invalid Perl sender configuration request")
	}
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Accept", "application/smokeping-config")
	safeClient := *client
	safeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := safeClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetch Perl sender configuration: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Perl sender bootstrap: HTTP %d", response.StatusCode)
	}
	contentTypes, protocols, keys := response.Header.Values("Content-Type"), response.Header.Values("Protocol"), response.Header.Values("Key")
	if len(contentTypes) != 1 {
		return nil, errors.New("invalid Perl sender bootstrap response headers")
	}
	if contentTypes[0] == "text/plain" && generation > 0 {
		data, err := io.ReadAll(io.LimitReader(response.Body, 1025))
		if err != nil || len(data) > 1024 || string(bytes.TrimSpace(data)) != "OK" {
			return nil, errors.New("invalid Perl sender no-change response")
		}
		return nil, nil
	}
	if contentTypes[0] != "application/smokeping-config" || len(protocols) != 1 || protocols[0] != "2" || len(keys) != 1 {
		return nil, errors.New("invalid Perl sender bootstrap response headers")
	}
	signature, err := hex.DecodeString(keys[0])
	if err != nil || len(signature) != md5.Size {
		return nil, errors.New("Perl sender configuration authentication failed")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, perlConfigMaxBytes+1))
	if err != nil || len(data) > perlConfigMaxBytes {
		return nil, errors.New("invalid or oversized Perl sender configuration")
	}
	mac = hmac.New(md5.New, secret)
	_, _ = mac.Write(data)
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return nil, errors.New("Perl sender configuration authentication failed")
	}
	cfg, err := DecodePerlSenderConfig(string(data))
	if err != nil {
		return nil, err
	}
	if cfg.Generation <= generation {
		return nil, errors.New("stale Perl sender configuration generation")
	}
	return &cfg, nil
}
