package smokeping

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/rpinz/ashtray/internal/logging"
	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/probe"
)

// EchoPingOptions contains the supported inherited EchoPing target settings.
type EchoPingOptions struct {
	Timeout, WaitTime, Size, Fill, Priority, TOS, IPVersion string
	Mode                                                    string
	URL, Port                                               string
	Plugin, DNSRequest, DNSType, WhoisRequest               string
	LDAPRequest, LDAPBase, LDAPScope                        string
	IgnoreCache, RevalidateData, AcceptRedirects            bool
	UDP, DNSTCP                                             bool
}

// IsEchoPing reports whether a native probe uses the EchoPing runner.
func IsEchoPing(name string) bool {
	switch name {
	case "EchoPing", "EchoPingChargen", "EchoPingDiscard", "EchoPingHttp", "EchoPingHttps", "EchoPingIcp", "EchoPingSmtp", "EchoPingPlugin", "EchoPingDNS", "EchoPingLDAP", "EchoPingWhois":
		return true
	default:
		return false
	}
}

func parseEchoPingOptions(values map[string]string, mode string) (EchoPingOptions, error) {
	options := EchoPingOptions{Timeout: "5", WaitTime: values["waittime"], Size: values["size"],
		Fill: values["fill"], Priority: values["priority"], TOS: values["tos"], IPVersion: values["ipversion"], Mode: mode}
	isHTTP := mode == "EchoPingHttp" || mode == "EchoPingHttps"
	isPlugin := mode == "EchoPingPlugin" || mode == "EchoPingDNS" || mode == "EchoPingLDAP" || mode == "EchoPingWhois"
	if isHTTP || mode == "EchoPingIcp" || mode == "EchoPingSmtp" || isPlugin {
		for _, key := range []string{"udp", "fill", "size"} {
			if _, ok := values[key]; ok {
				return EchoPingOptions{}, fmt.Errorf("%s does not support %s", mode, key)
			}
		}
	}
	if isHTTP || mode == "EchoPingIcp" {
		if isHTTP {
			options.Timeout, options.URL = "10", "/"
		}
		if value, ok := values["url"]; ok {
			if strings.ContainsAny(value, "\x00\r\n") {
				return EchoPingOptions{}, errors.New("invalid EchoPing URL")
			}
			options.URL = value
		}
		if options.URL == "" {
			return EchoPingOptions{}, fmt.Errorf("%s requires url", mode)
		}
	} else if _, ok := values["url"]; ok {
		return EchoPingOptions{}, fmt.Errorf("%s does not support url", mode)
	}
	if isHTTP {
		for key, dst := range map[string]*bool{"ignore_cache": &options.IgnoreCache, "revalidate_data": &options.RevalidateData, "accept_redirects": &options.AcceptRedirects} {
			if value, ok := values[key]; ok {
				*dst = value != "0" && value != "no"
			}
		}
	} else {
		for _, key := range []string{"ignore_cache", "revalidate_data", "accept_redirects"} {
			if _, ok := values[key]; ok {
				return EchoPingOptions{}, fmt.Errorf("%s does not support %s", mode, key)
			}
		}
	}
	if mode == "EchoPingChargen" {
		if _, ok := values["udp"]; ok {
			return EchoPingOptions{}, errors.New("EchoPingChargen does not support UDP")
		}
	}
	allowed := map[string]bool{}
	if isPlugin {
		allowed["plugin"] = true
		switch mode {
		case "EchoPingDNS":
			options.Plugin, options.DNSType = "dns", "A"
			allowed["dns_request"], allowed["dns_type"], allowed["dns_tcp"] = true, true, true
			options.DNSRequest = values["dns_request"]
			if value, ok := values["dns_type"]; ok {
				options.DNSType = value
			}
			options.DNSTCP = values["dns_tcp"] != "" && values["dns_tcp"] != "0" && values["dns_tcp"] != "no"
			if options.DNSRequest == "" || strings.HasPrefix(options.DNSRequest, "-") {
				return EchoPingOptions{}, errors.New("EchoPingDNS requires a valid dns_request")
			}
		case "EchoPingLDAP":
			options.Plugin = "ldap"
			allowed["ldap_request"], allowed["ldap_base"], allowed["ldap_scope"] = true, true, true
			options.LDAPRequest, options.LDAPBase, options.LDAPScope = values["ldap_request"], values["ldap_base"], values["ldap_scope"]
		case "EchoPingWhois":
			options.Plugin = "whois"
			allowed["whois_request"] = true
			options.WhoisRequest = values["whois_request"]
			if options.WhoisRequest == "" || strings.HasPrefix(options.WhoisRequest, "-") {
				return EchoPingOptions{}, errors.New("EchoPingWhois requires a valid whois_request")
			}
		}
		if value, ok := values["plugin"]; ok {
			options.Plugin = value
		}
		if options.Plugin == "" || strings.HasPrefix(options.Plugin, "-") || strings.ContainsAny(options.Plugin, "\x00\r\n") {
			return EchoPingOptions{}, fmt.Errorf("%s requires a valid plugin", mode)
		}
	}
	for _, key := range []string{"plugin", "dns_request", "dns_type", "dns_tcp", "ldap_request", "ldap_base", "ldap_scope", "whois_request"} {
		if value, exists := values[key]; exists && (!allowed[key] || strings.ContainsAny(value, "\x00\r\n")) {
			return EchoPingOptions{}, fmt.Errorf("%s does not support invalid %s", mode, key)
		}
	}
	if value, ok := values["timeout"]; ok {
		options.Timeout = value
	}
	for key, value := range map[string]string{"timeout": options.Timeout, "waittime": options.WaitTime} {
		if value == "" {
			continue
		}
		n, err := strconv.ParseFloat(value, 64)
		if err != nil || !secondsValue.MatchString(value) || math.IsInf(n, 0) || n > 300 {
			return EchoPingOptions{}, fmt.Errorf("invalid EchoPing %s", key)
		}
	}
	for key, value := range map[string]string{"size": options.Size, "priority": options.Priority} {
		if value == "" {
			continue
		}
		n, err := strconv.Atoi(value)
		if err != nil || !digitsValue.MatchString(value) || n > 65535 || (key == "priority" && n > 255) {
			return EchoPingOptions{}, fmt.Errorf("invalid EchoPing %s", key)
		}
	}
	if options.Fill != "" && (len(options.Fill) != 1 || options.Fill[0] < 33 || options.Fill[0] > 126) {
		return EchoPingOptions{}, errors.New("EchoPing fill must be one printable ASCII character")
	}
	if options.TOS != "" {
		base, value := 10, options.TOS
		if strings.HasPrefix(value, "0x") {
			base, value = 16, value[2:]
		}
		if _, err := strconv.ParseUint(value, base, 8); err != nil {
			return EchoPingOptions{}, errors.New("invalid EchoPing tos")
		}
	}
	if options.IPVersion != "" && options.IPVersion != "4" && options.IPVersion != "6" {
		return EchoPingOptions{}, errors.New("invalid EchoPing ipversion")
	}
	if value, ok := values["udp"]; ok {
		options.UDP = value != "0" && value != "no"
		if mode == "EchoPingDiscard" && options.UDP {
			return EchoPingOptions{}, errors.New("EchoPingDiscard UDP is not supported")
		}
	}
	return options, nil
}

// EchoPingProbe invokes echoping's TCP or UDP echo service.
type EchoPingProbe struct {
	Name, Command, Host string
	Count               int
	Interval            time.Duration
	Options             EchoPingOptions
}

var echoElapsed = regexp.MustCompile(`^Elapsed time: ([0-9]+\.[0-9]+) seconds`)

// Once performs one EchoPing measurement cycle.
func (p EchoPingProbe) Once(ctx context.Context) (message.Message, error) {
	if p.Name == "" || p.Command == "" || p.Host == "" || strings.HasPrefix(p.Host, "-") ||
		strings.ContainsAny(p.Host, " \t\r\n\x00") || p.Count < 1 || p.Count > 1000 || p.Interval <= 0 {
		return message.Message{}, errors.New("invalid SmokePing EchoPing probe")
	}
	options := p.Options
	args := []string{"-t", options.Timeout}
	for _, entry := range [][2]string{{"-w", options.WaitTime}, {"-s", options.Size}, {"-P", options.TOS}, {"-p", options.Priority}, {"-f", options.Fill}} {
		if entry[1] != "" {
			args = append(args, entry[0], entry[1])
		}
	}
	if options.IPVersion != "" {
		args = append(args, "-"+options.IPVersion)
	}
	switch options.Mode {
	case "EchoPingChargen":
		if options.UDP {
			return message.Message{}, errors.New("EchoPingChargen does not support UDP")
		}
		args = append(args, "-c")
	case "EchoPingDiscard":
		if options.UDP {
			return message.Message{}, errors.New("EchoPingDiscard UDP is not supported")
		}
		args = append(args, "-d")
	case "EchoPingSmtp", "EchoPingIcp":
		if options.UDP || options.Size != "" || options.Fill != "" {
			return message.Message{}, errors.New("invalid EchoPing protocol options")
		}
		if options.Mode == "EchoPingSmtp" {
			args = append(args, "-S")
		} else {
			if options.URL == "" || strings.ContainsAny(options.URL, "\x00\r\n") {
				return message.Message{}, errors.New("invalid EchoPing ICP URL")
			}
			args = append(args, "-i", options.URL)
		}
	case "EchoPingPlugin", "EchoPingDNS", "EchoPingLDAP", "EchoPingWhois":
		if options.UDP || options.Size != "" || options.Fill != "" || options.Plugin == "" || strings.HasPrefix(options.Plugin, "-") {
			return message.Message{}, errors.New("invalid EchoPing plugin options")
		}
		args = append(args, "-m", options.Plugin)
	case "EchoPingHttp", "EchoPingHttps":
		if options.UDP || options.Size != "" || options.Fill != "" || options.URL == "" || strings.ContainsAny(options.URL, "\x00\r\n") {
			return message.Message{}, errors.New("invalid EchoPing HTTP options")
		}
		if options.Mode == "EchoPingHttps" {
			args = append(args, "-C")
		}
		args = append(args, "-h", options.URL)
		if options.IgnoreCache {
			args = append(args, "-A")
		}
		if options.RevalidateData {
			args = append(args, "-a")
		}
		if options.AcceptRedirects {
			args = append(args, "-R")
		}
	case "", "EchoPing":
	default:
		return message.Message{}, errors.New("invalid EchoPing mode")
	}
	if options.UDP {
		args = append(args, "-u")
	}
	host := p.Host
	if options.Port != "" {
		host += ":" + options.Port
	}
	args = append(args, "-n", strconv.Itoa(p.Count), host)
	switch options.Mode {
	case "EchoPingDNS":
		if options.DNSRequest == "" || options.DNSType == "" || strings.HasPrefix(options.DNSRequest, "-") {
			return message.Message{}, errors.New("invalid EchoPing DNS options")
		}
		args = append(args, "-t", options.DNSType)
		if options.DNSTCP {
			args = append(args, "--tcp")
		}
		args = append(args, options.DNSRequest)
	case "EchoPingLDAP":
		for _, entry := range [][2]string{{"-r", options.LDAPRequest}, {"-b", options.LDAPBase}, {"-s", options.LDAPScope}} {
			if entry[1] != "" && entry[1] != "0" {
				args = append(args, entry[0], entry[1])
			}
		}
	case "EchoPingWhois":
		if options.WhoisRequest == "" || strings.HasPrefix(options.WhoisRequest, "-") {
			return message.Message{}, errors.New("invalid EchoPing Whois request")
		}
		args = append(args, options.WhoisRequest)
	}
	ts := float64(time.Now().UnixNano()) / float64(time.Second)
	cmd := probe.NewCommand(ctx, p.Command, args...)
	var output boundedOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	err := probe.RunCommand(ctx, cmd)
	if probe.HasCleanupError(err) {
		return message.Message{}, err
	}
	if ctx.Err() != nil {
		return message.Message{}, ctx.Err()
	}
	if output.overflow {
		return message.Message{}, errors.New("echoping output exceeds 16 MiB")
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return message.Message{}, fmt.Errorf("echoping failed: %w", err)
		}
		logging.Printf("ashtray.smokeping.echoping", "WARNING", "probe %q: echoping exited: %v", p.Name, err)
	}
	var values []float64
	for _, line := range strings.Split(output.String(), "\n") {
		match := echoElapsed.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		value, err := strconv.ParseFloat(match[1], 64)
		if err != nil || math.IsInf(value*1000, 0) {
			return message.Message{}, errors.New("invalid echoping elapsed time")
		}
		values = append(values, value*1000)
		if len(values) > p.Count {
			return message.Message{}, errors.New("echoping returned more results than requested")
		}
	}
	return sampleMessage(p.Name, p.Host, p.Count, ts, values)
}

// Run repeatedly measures and emits EchoPing results.
func (p EchoPingProbe) Run(ctx context.Context, emit func(message.Message) error) error {
	return probe.RunTimed(ctx, p.Interval, p.Once, emit)
}
