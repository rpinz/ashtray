package smokeping

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

// CurlOptions contains the supported inherited Curl target settings.
type CurlOptions struct {
	URLFormat, Agent, Interface, Expect                         string
	WriteOut                                                    string
	Timeout                                                     int
	Insecure, Follow, IncludeRedirects, RequireSuccess, Another bool
	FailOnHTTPError                                             bool
}

func parseCurlOptions(values map[string]string, host string, another bool) (CurlOptions, error) {
	options := CurlOptions{URLFormat: values["urlformat"], Agent: values["agent"], Interface: values["interface"], Expect: values["expect"], WriteOut: values["write_out"], Timeout: 10, Another: another}
	if another && (values["expect"] != "" || values["require_zero_status"] != "") {
		return CurlOptions{}, errors.New("AnotherCurl does not support expect or require_zero_status")
	}
	if !another && options.WriteOut != "" {
		return CurlOptions{}, errors.New("Curl does not support write_out")
	}
	if another && options.WriteOut != "" {
		switch options.WriteOut {
		case "time_total", "time_namelookup", "time_redirect", "time_connect", "time_appconnect", "time_pretransfer", "time_starttransfer":
		default:
			return CurlOptions{}, errors.New("unsupported AnotherCurl write_out")
		}
	}
	if options.URLFormat == "" {
		return CurlOptions{}, errors.New("Curl requires urlformat")
	}
	for _, url := range strings.Fields(strings.ReplaceAll(options.URLFormat, "%host%", host)) {
		if strings.HasPrefix(url, "-") {
			return CurlOptions{}, errors.New("Curl URL must not be an option")
		}
	}
	if strings.ContainsAny(options.Interface, " \t\r\n") || strings.HasPrefix(options.Agent, "\"") ||
		strings.HasPrefix(options.Agent, "'") || strings.HasSuffix(options.Agent, "\"") || strings.HasSuffix(options.Agent, "'") {
		return CurlOptions{}, errors.New("invalid Curl agent or interface")
	}
	if timeout, ok := values["timeout"]; ok {
		n, err := strconv.Atoi(timeout)
		if err != nil || !digitsValue.MatchString(timeout) || n > math.MaxInt32 {
			return CurlOptions{}, errors.New("invalid Curl timeout")
		}
		options.Timeout = n
	}
	for key, dest := range map[string]*bool{
		"follow_redirects": &options.Follow, "include_redirects": &options.IncludeRedirects,
		"require_zero_status": &options.RequireSuccess, "fail_on_http_error": &options.FailOnHTTPError,
	} {
		if value, ok := values[key]; ok {
			if value != "yes" && value != "no" {
				return CurlOptions{}, fmt.Errorf("invalid Curl %s", key)
			}
			*dest = value == "yes"
		}
	}
	if value, ok := values["insecure_ssl"]; ok {
		if value != "0" && value != "1" {
			return CurlOptions{}, errors.New("invalid Curl insecure_ssl")
		}
		options.Insecure = value == "1"
	}
	if err := validateHTTPFailureURLs(options, host); err != nil {
		return CurlOptions{}, err
	}
	return options, nil
}

func validateHTTPFailureURLs(options CurlOptions, host string) error {
	if !options.FailOnHTTPError {
		return nil
	}
	for _, raw := range strings.Fields(strings.ReplaceAll(options.URLFormat, "%host%", host)) {
		parsed, err := url.ParseRequestURI(raw)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return errors.New("fail_on_http_error requires HTTP or HTTPS URLs")
		}
	}
	return nil
}

// CurlProbe measures transfers using SmokePing's Curl timing calculation.
type CurlProbe struct {
	Name, Command, Host string
	Count               int
	Interval            time.Duration
	Options             CurlOptions
}

var curlTiming = regexp.MustCompile(`Time: ([0-9]+\.[0-9]+) DNS time: ([0-9]+\.[0-9]+) Redirect time: ([0-9]+\.[0-9]+)?`)
var anotherCurlTiming = regexp.MustCompile(`^Total: ([0-9]+\.[0-9]+) DNS: ([0-9]+\.[0-9]+) Redirect: ([0-9]+\.[0-9]+) Connect: ([0-9]+\.[0-9]+) Appconnect: ([0-9]+\.[0-9]+) Pretransfert: ([0-9]+\.[0-9]+) Starttransfert: ([0-9]+\.[0-9]+)?`)

type boundedOutput struct {
	buffer   bytes.Buffer
	overflow bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	const limit = 16 << 20
	if len(p) > limit-b.buffer.Len() {
		b.overflow = true
		return 0, errors.New("curl output exceeds 16 MiB")
	}
	return b.buffer.Write(p)
}

func (b *boundedOutput) String() string { return b.buffer.String() }
func (b *boundedOutput) Bytes() []byte  { return b.buffer.Bytes() }

// Once performs one Curl measurement cycle.
func (p CurlProbe) Once(ctx context.Context) (message.Message, error) {
	if p.Name == "" || p.Command == "" || p.Host == "" || p.Count < 1 || p.Count > 1000 || p.Interval <= 0 {
		return message.Message{}, errors.New("invalid SmokePing Curl probe")
	}
	options := p.Options
	urls := strings.Fields(strings.ReplaceAll(options.URLFormat, "%host%", p.Host))
	if len(urls) == 0 || options.Timeout < 0 || options.Timeout > math.MaxInt32 {
		return message.Message{}, errors.New("invalid SmokePing Curl options")
	}
	for _, url := range urls {
		if strings.HasPrefix(url, "-") {
			return message.Message{}, errors.New("Curl URL must not be an option")
		}
	}
	if err := validateHTTPFailureURLs(options, p.Host); err != nil {
		return message.Message{}, err
	}
	args := []string{"--silent", "--show-error", "-m", strconv.Itoa(options.Timeout)}
	if options.FailOnHTTPError {
		args = append(args, "--fail", "--fail-early")
	}
	if options.Agent != "" {
		args = append(args, "-A", options.Agent)
	}
	if options.Interface != "" {
		args = append(args, "--interface", options.Interface)
	}
	if options.Another {
		for range urls {
			args = append(args, "-o", "/dev/null")
		}
		args = append(args, "-w", "Total: %{time_total} DNS: %{time_namelookup} Redirect: %{time_redirect} Connect: %{time_connect} Appconnect: %{time_appconnect} Pretransfert: %{time_pretransfer} Starttransfert: %{time_starttransfer}\\n")
	} else {
		args = append(args, "-w", "Time: %{time_total} DNS time: %{time_namelookup} Redirect time: %{time_redirect}\\n")
	}
	if options.Insecure {
		args = append(args, "-k")
	}
	if options.Follow {
		args = append(args, "-L")
	}
	args = append(args, urls...)
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	values := make([]float64, 0, p.Count)
	for i := 0; i < p.Count; i++ {
		attempt := ctx
		cancel := func() {}
		if options.Timeout > 0 {
			timeout := time.Duration(math.MaxInt64)
			maxSeconds := int64((time.Duration(math.MaxInt64) - time.Second) / time.Second)
			if int64(options.Timeout) <= maxSeconds/int64(len(urls)) {
				timeout = time.Duration(int64(options.Timeout)*int64(len(urls)))*time.Second + time.Second
			}
			attempt, cancel = context.WithTimeout(ctx, timeout)
		}
		stdout, stderr, err := runBoundedProbe(attempt, p.Command, args)
		timedOut := errors.Is(attempt.Err(), context.DeadlineExceeded)
		cancel()
		if probe.HasCleanupError(err) {
			return message.Message{}, err
		}
		if ctx.Err() != nil {
			return message.Message{}, ctx.Err()
		}
		if timedOut {
			logging.Printf("ashtray.smokeping.curl", "WARNING", "probe %q: curl attempt %d timed out", p.Name, i+1)
			continue
		}
		if stdout.overflow || stderr.overflow {
			logging.Printf("ashtray.smokeping.curl", "WARNING", "probe %q: curl attempt %d output exceeds 16 MiB per stream", p.Name, i+1)
			continue
		}
		if err != nil {
			var exit *exec.ExitError
			if errors.Is(err, errProbePipeDrain) {
				logging.Printf("ashtray.smokeping.curl", "WARNING", "probe %q: curl attempt %d pipes did not close", p.Name, i+1)
				continue
			}
			if !errors.As(err, &exit) {
				return message.Message{}, fmt.Errorf("curl failed: %w", err)
			}
			detail := strings.TrimSpace(stderr.String())
			if len(detail) > 4096 {
				detail = detail[:4096] + "..."
			}
			logging.Printf("ashtray.smokeping.curl", "WARNING", "probe %q: curl attempt %d failed: %v: %s", p.Name, i+1, err, detail)
			if options.RequireSuccess || options.FailOnHTTPError {
				continue
			}
		}
		var seconds float64
		found, expected := false, options.Expect == ""
		for _, line := range strings.Split(stdout.String(), "\n") {
			if strings.Contains(line, options.Expect) {
				expected = true
			}
			match := curlTiming.FindStringSubmatch(line)
			if options.Another {
				match = anotherCurlTiming.FindStringSubmatch(line)
			}
			if match == nil {
				continue
			}
			times := make([]float64, len(match)-1)
			for j := range times {
				if match[j+1] == "" {
					continue
				}
				times[j], err = strconv.ParseFloat(match[j+1], 64)
				if err != nil || math.IsInf(times[j], 0) {
					return message.Message{}, errors.New("invalid curl timing")
				}
			}
			selected := times[0] - times[1]
			if options.Another && options.WriteOut != "" {
				index := map[string]int{"time_total": 0, "time_namelookup": 1, "time_redirect": 2, "time_connect": 3, "time_appconnect": 4, "time_pretransfer": 5, "time_starttransfer": 6}
				i, ok := index[options.WriteOut]
				if !ok {
					return message.Message{}, errors.New("unsupported AnotherCurl write_out")
				}
				selected = times[i]
			}
			seconds += selected
			if options.IncludeRedirects {
				seconds += times[2]
			}
			found = true
		}
		if found && expected {
			if seconds < 0 || math.IsInf(seconds*1000, 0) {
				return message.Message{}, errors.New("invalid curl transfer time")
			}
			values = append(values, seconds*1000)
		} else if !found {
			logging.Printf("ashtray.smokeping.curl", "WARNING", "probe %q: curl attempt %d returned no timing", p.Name, i+1)
		} else {
			logging.Printf("ashtray.smokeping.curl", "WARNING", "probe %q: curl attempt %d did not match expected content", p.Name, i+1)
		}
	}
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

// Run repeatedly measures and emits Curl results.
func (p CurlProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	return probe.RunTimed(ctx, p.Interval, p.Once, emit)
}
