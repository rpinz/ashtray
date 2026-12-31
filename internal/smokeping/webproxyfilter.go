package smokeping

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

const (
	defaultWebProxyFilterUserAgent = "SmokePing/2.x (WebProxyFilter Probe)"
	maxWebProxyFilterResponseSize  = 16 << 20
)

// WebProxyFilterOptions contains the supported native WebProxyFilter settings.
type WebProxyFilterOptions struct {
	DenyRE      *regexp.Regexp
	DenyREText  string
	MoreHosts   []string
	Timeout     time.Duration
	MinInterval time.Duration
	UserAgent   string
	MaxSize     int64
}

// WebProxyFilterProbe retrieves denied-page responses and records violations as loss.
type WebProxyFilterProbe struct {
	Name, Host string
	Count      int
	Interval   time.Duration
	Options    WebProxyFilterOptions
}

// Once performs one WebProxyFilter measurement cycle.
func (p WebProxyFilterProbe) Once(ctx context.Context) (message.Message, error) {
	o := p.Options
	if p.Name == "" || p.Count < 1 || p.Count > 1000 || p.Interval <= 0 ||
		o.DenyRE == nil || o.Timeout <= 0 || o.Timeout > 300*time.Second ||
		o.MinInterval < 0 || o.MinInterval > 24*time.Hour || o.MaxSize < 1 ||
		o.MaxSize > maxWebProxyFilterResponseSize || !validWebProxyFilterUserAgent(o.UserAgent) {
		return message.Message{}, errors.New("invalid SmokePing WebProxyFilter probe")
	}
	hosts := make([]string, 0, len(o.MoreHosts)+1)
	hosts = append(hosts, p.Host)
	hosts = append(hosts, o.MoreHosts...)
	if len(hosts) > p.Count {
		return message.Message{}, fmt.Errorf("WebProxyFilter has %d hosts but only %d ping slots", len(hosts), p.Count)
	}
	for _, host := range hosts {
		if _, err := webProxyFilterURL(host); err != nil {
			return message.Message{}, err
		}
	}

	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		transport = &http.Transport{Proxy: http.ProxyFromEnvironment}
	} else {
		transport = transport.Clone()
	}
	// Closing a partial response must not make the transport drain its remainder.
	transport.DisableKeepAlives = true
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if len(via) == 0 || req.URL.Scheme != "http" || !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			return errors.New("refused cross-origin or non-HTTP redirect")
		}
		return nil
	}}
	values := make([]float64, 0, p.Count)
	var previousElapsed time.Duration
	timestamp := float64(time.Now().UnixNano()) / float64(time.Second)
	for i := 0; i < p.Count; i++ {
		if i > 0 && o.MinInterval > previousElapsed {
			if err := waitContext(ctx, o.MinInterval-previousElapsed); err != nil {
				return message.Message{}, err
			}
		}
		host := hosts[i%len(hosts)]
		address, _ := webProxyFilterURL(host)
		start := time.Now()
		attemptCtx, cancel := context.WithTimeout(ctx, o.Timeout)
		request, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, address, nil)
		if err == nil {
			request.Header.Set("User-Agent", o.UserAgent)
			var response *http.Response
			response, err = client.Do(request)
			if err == nil {
				body, readErr := io.ReadAll(io.LimitReader(response.Body, o.MaxSize))
				closeErr := response.Body.Close()
				elapsed := time.Since(start)
				switch {
				case readErr != nil:
					err = readErr
				case closeErr != nil:
					err = closeErr
				case response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices:
					logging.Printf("ashtray.smokeping.webproxyfilter", "WARNING",
						"probe %q: target %q returned HTTP %s", p.Name, host, response.Status)
				case !o.DenyRE.Match(body):
					content := strings.ToValidUTF8(string(body), "�")
					content = strings.Join(strings.Fields(content), " ")
					if len(content) > 80 {
						end := 80
						for end > 0 && !utf8.RuneStart(content[end]) {
							end--
						}
						content = content[:end] + " ..."
					}
					logging.Printf("ashtray.smokeping.webproxyfilter", "WARNING",
						"probe %q: target %q returned unexpected content: %s", p.Name, host, content)
				default:
					values = append(values, float64(elapsed)/float64(time.Millisecond))
				}
			}
		}
		cancel()
		previousElapsed = time.Since(start)
		if err != nil {
			if ctx.Err() != nil {
				return message.Message{}, ctx.Err()
			}
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(attemptCtx.Err(), context.DeadlineExceeded) {
				logging.Printf("ashtray.smokeping.webproxyfilter", "WARNING",
					"probe %q: request to %q timed out after %s", p.Name, host, o.Timeout)
			} else {
				logging.Printf("ashtray.smokeping.webproxyfilter", "WARNING",
					"probe %q: request to %q failed: %v", p.Name, host, err)
			}
		}
	}
	return sampleMessage(p.Name, p.Host, p.Count, timestamp, values)
}

// Run repeatedly measures and emits WebProxyFilter results.
func (p WebProxyFilterProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	return probe.RunTimed(ctx, p.Interval, p.Once, emit)
}

func webProxyFilterURL(host string) (string, error) {
	if host == "" || strings.ContainsAny(host, "\x00\r\n\t /\\?#") || strings.Contains(host, "@") {
		return "", fmt.Errorf("invalid WebProxyFilter host %q", host)
	}
	parsed, err := url.Parse("http://" + host)
	if err != nil || parsed.Scheme != "http" || parsed.Host != host || parsed.User != nil ||
		parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("invalid WebProxyFilter host %q", host)
	}
	if parsed.Hostname() == "" {
		return "", fmt.Errorf("invalid WebProxyFilter host %q", host)
	}
	hostname := parsed.Hostname()
	ip := net.ParseIP(hostname)
	if strings.HasSuffix(host, ":") ||
		(strings.Contains(hostname, ":") && ip == nil) ||
		(ip == nil && !strings.Contains(hostname, ":") && !validWebProxyFilterDNSName(hostname)) {
		return "", fmt.Errorf("invalid WebProxyFilter host %q", host)
	}
	if port := parsed.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("invalid WebProxyFilter port in host %q", host)
		}
	}
	return parsed.String(), nil
}

func validWebProxyFilterDNSName(host string) bool {
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') &&
				!(c >= '0' && c <= '9') && c != '-' {
				return false
			}
		}
	}
	return true
}

func waitContext(ctx context.Context, duration time.Duration) error {
	if duration <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func parseWebProxyFilterProbeDefaults(values map[string]string) (WebProxyFilterOptions, error) {
	options := WebProxyFilterOptions{
		MinInterval: time.Second, UserAgent: defaultWebProxyFilterUserAgent, MaxSize: 2000,
	}
	if value, ok := values["min_interval"]; ok {
		seconds, err := strconv.ParseFloat(value, 64)
		if err != nil || !secondsValue.MatchString(value) || math.IsInf(seconds, 0) || seconds < 0 || seconds > 86400 {
			return WebProxyFilterOptions{}, errors.New("invalid WebProxyFilter min_interval")
		}
		options.MinInterval = time.Duration(seconds * float64(time.Second))
	}
	if value, ok := values["useragent"]; ok {
		if !validWebProxyFilterUserAgent(value) {
			return WebProxyFilterOptions{}, errors.New("invalid WebProxyFilter useragent")
		}
		options.UserAgent = value
	}
	if value, ok := values["maxsize"]; ok {
		size, err := strconv.ParseInt(value, 10, 64)
		if err != nil || !digitsValue.MatchString(value) || size < 1 || size > maxWebProxyFilterResponseSize {
			return WebProxyFilterOptions{}, fmt.Errorf("WebProxyFilter maxsize must be between 1 and %d bytes", maxWebProxyFilterResponseSize)
		}
		options.MaxSize = size
	}
	if value, ok := values["deny_re"]; ok {
		re, err := compileWebProxyFilterRE(value)
		if err != nil {
			return WebProxyFilterOptions{}, err
		}
		options.DenyREText, options.DenyRE = value, re
	}
	return options, nil
}

func validWebProxyFilterUserAgent(value string) bool {
	if value == "" || len(value) > 1024 {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] > 0x7e {
			return false
		}
	}
	return true
}

func parseWebProxyFilterTargetOptions(defaults WebProxyFilterOptions, values map[string]string) (WebProxyFilterOptions, error) {
	options := defaults
	options.MoreHosts = nil
	options.Timeout = 2 * time.Second
	if value, ok := values["timeout"]; ok {
		seconds, err := strconv.Atoi(value)
		if err != nil || !digitsValue.MatchString(value) || seconds < 1 || seconds > 300 {
			return WebProxyFilterOptions{}, errors.New("WebProxyFilter timeout must be between 1 and 300 seconds")
		}
		options.Timeout = time.Duration(seconds) * time.Second
	}
	if value, ok := values["deny_re"]; ok {
		re, err := compileWebProxyFilterRE(value)
		if err != nil {
			return WebProxyFilterOptions{}, err
		}
		options.DenyREText, options.DenyRE = value, re
	}
	if options.DenyRE == nil {
		return WebProxyFilterOptions{}, errors.New("WebProxyFilter requires deny_re")
	}
	if value, ok := values["more_hosts"]; ok {
		for _, host := range strings.Split(value, ",") {
			host = strings.TrimSpace(host)
			if _, err := webProxyFilterURL(host); err != nil {
				return WebProxyFilterOptions{}, fmt.Errorf("invalid WebProxyFilter more_hosts entry: %w", err)
			}
			options.MoreHosts = append(options.MoreHosts, host)
		}
	}
	return options, nil
}

func compileWebProxyFilterRE(value string) (*regexp.Regexp, error) {
	if value == "" || len(value) > 64<<10 {
		return nil, errors.New("WebProxyFilter deny_re must be nonempty and at most 64 KiB")
	}
	if containsWebProxyFilterLookaround(value) {
		return nil, errors.New("WebProxyFilter deny_re uses Perl look-around, which Go RE2 does not support")
	}
	if containsWebProxyFilterBackreference(value) {
		return nil, errors.New("WebProxyFilter deny_re uses a Perl backreference, which Go RE2 does not support")
	}
	re, err := regexp.Compile("(?ism)" + value)
	if err != nil {
		return nil, fmt.Errorf("invalid WebProxyFilter deny_re: %w", err)
	}
	return re, nil
}

func containsWebProxyFilterLookaround(value string) bool {
	inClass := false
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '\\':
			i++
		case '[':
			inClass = true
		case ']':
			inClass = false
		default:
			if !inClass && (strings.HasPrefix(value[i:], "(?<=") ||
				strings.HasPrefix(value[i:], "(?<!") || strings.HasPrefix(value[i:], "(?=") ||
				strings.HasPrefix(value[i:], "(?!")) {
				return true
			}
		}
	}
	return false
}

func containsWebProxyFilterBackreference(value string) bool {
	inClass := false
	for i := 0; i+1 < len(value); i++ {
		if value[i] == '[' {
			inClass = true
			continue
		}
		if value[i] == ']' {
			inClass = false
			continue
		}
		if value[i] != '\\' {
			if !inClass && strings.HasPrefix(value[i:], "(?P=") {
				return true
			}
			continue
		}
		if inClass {
			i++
			continue
		}
		switch value[i+1] {
		case '1', '2', '3', '4', '5', '6', '7', '8', '9':
			return true
		case 'g':
			if i+2 < len(value) && (value[i+2] == '{' || value[i+2] == '-' ||
				value[i+2] == '+' || value[i+2] >= '0' && value[i+2] <= '9') {
				return true
			}
		case 'k':
			if i+2 < len(value) && (value[i+2] == '<' || value[i+2] == '\'' || value[i+2] == '{') {
				return true
			}
		default:
			i++
		}
	}
	return false
}
