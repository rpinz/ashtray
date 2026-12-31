package smokeping

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// PerlSenderConfiguration is a validated subset of a Perl master
// configuration. The caller must authenticate the complete response first.
type PerlSenderConfiguration struct {
	Generation         int64
	Serial             bool
	Assignments        []SenderAssignment
	ForkControls       map[string]PerlForkControl `json:",omitempty"`
	ForkTargetTimeouts map[string]time.Duration   `json:",omitempty"`
	SSHInitHost        string                     `json:",omitempty"`
}

// PerlForkControl contains bounded, non-executable basefork settings.
type PerlForkControl struct {
	Forks, TimeoutSeconds int
	Timeout               time.Duration `json:",omitempty"`
}

func isPerlEchoPing(name string) bool {
	switch name {
	case "EchoPing", "EchoPingChargen", "EchoPingDiscard", "EchoPingSmtp":
		return true
	}
	return false
}

func isPerlLocalEchoPing(name string) bool {
	switch name {
	case "EchoPingHttp", "EchoPingHttps", "EchoPingIcp", "EchoPingPlugin", "EchoPingDNS", "EchoPingLDAP", "EchoPingWhois":
		return true
	}
	return false
}

func perlEchoTimeout(value string) (time.Duration, error) {
	parts := strings.SplitN(value, ".", 2)
	if !secondsValue.MatchString(value) || (len(parts) == 2 && len(parts[1]) > 9) {
		return 0, fmt.Errorf("invalid Perl EchoPing timeout")
	}
	duration, err := time.ParseDuration(value + "s")
	if err != nil || duration < 0 || duration > 300*time.Second {
		return 0, fmt.Errorf("invalid Perl EchoPing timeout")
	}
	return duration, nil
}

// DecodePerlSenderConfig converts authenticated Perl configuration data to
// typed assignments for the supported probe families.
func DecodePerlSenderConfig(data string) (PerlSenderConfiguration, error) {
	root, err := parsePerlConfigData(data)
	if err != nil {
		return PerlSenderConfiguration{}, err
	}
	for key := range root {
		switch key {
		case "__last", "General", "Database", "Probes", "Targets":
		default:
			return PerlSenderConfiguration{}, fmt.Errorf("unsupported Perl configuration section")
		}
	}
	generation, err := perlScalar(root["__last"])
	if err != nil {
		return PerlSenderConfiguration{}, fmt.Errorf("invalid Perl configuration generation")
	}
	last, err := strconv.ParseInt(generation, 10, 64)
	if err != nil || last <= 0 {
		return PerlSenderConfiguration{}, fmt.Errorf("invalid Perl configuration generation")
	}
	general, ok := root["General"].(map[string]any)
	if !ok {
		return PerlSenderConfiguration{}, fmt.Errorf("invalid Perl General section")
	}
	database, ok := root["Database"].(map[string]any)
	if !ok {
		return PerlSenderConfiguration{}, fmt.Errorf("invalid Perl Database section")
	}
	probes, ok := root["Probes"].(map[string]any)
	if !ok {
		return PerlSenderConfiguration{}, fmt.Errorf("invalid Perl Probes section")
	}
	targets, ok := root["Targets"].(map[string]any)
	if !ok {
		return PerlSenderConfiguration{}, fmt.Errorf("invalid Perl Targets section")
	}
	mode := "yes"
	if value, exists := general["concurrentprobes"]; exists {
		mode, err = perlScalar(value)
		if err != nil || (mode != "yes" && mode != "no") {
			return PerlSenderConfiguration{}, fmt.Errorf("invalid Perl scheduling mode")
		}
	}
	step, err := perlScalar(database["step"])
	if err != nil {
		return PerlSenderConfiguration{}, fmt.Errorf("invalid Perl database step")
	}
	pings, err := perlScalar(database["pings"])
	if err != nil {
		return PerlSenderConfiguration{}, fmt.Errorf("invalid Perl database pings")
	}
	offset := ""
	if value, exists := general["offset"]; exists {
		offset, err = perlScalar(value)
		if err != nil {
			return PerlSenderConfiguration{}, fmt.Errorf("invalid Perl schedule offset")
		}
	}
	var text strings.Builder
	fmt.Fprintf(&text, "*** General ***\ndatadir = /tmp\nconcurrentprobes = %s\n", mode)
	if offset != "" {
		fmt.Fprintf(&text, "offset = %s\n", offset)
	}
	fmt.Fprintf(&text, "*** Database ***\nstep = %s\npings = %s\n", step, pings)
	archives, ok := database["_table"].([]any)
	if !ok || len(archives) == 0 || len(archives) > 100 {
		return PerlSenderConfiguration{}, fmt.Errorf("invalid Perl database archives")
	}
	for _, row := range archives {
		fields, ok := row.([]any)
		if !ok || len(fields) != 4 {
			return PerlSenderConfiguration{}, fmt.Errorf("invalid Perl database archive")
		}
		for i, field := range fields {
			scalar, err := perlScalar(field)
			if err != nil || scalar == "" || strings.ContainsAny(scalar, " \t") {
				return PerlSenderConfiguration{}, fmt.Errorf("invalid Perl database archive")
			}
			if i != 0 {
				text.WriteByte(' ')
			}
			text.WriteString(scalar)
		}
		text.WriteByte('\n')
	}
	prefix := text.String()
	cache := make(map[string]perlSenderProbe)
	resolve := func(name string) (perlSenderProbe, error) {
		if cached, ok := cache[name]; ok {
			return cached, nil
		}
		if name != "FPing" && name != "FPing6" && name != "RemoteFPing" && name != "NFSping" && name != "DNS" && name != "AnotherDNS" && name != "AnotherSSH" && name != "SSH" && name != "TCPPing" && name != "TraceroutePing" && name != "Curl" && name != "AnotherCurl" && name != "Qstat" && name != "SipSak" && name != "IRTT" && name != "WebProxyFilter" && name != "SendEmail" && !isPerlEchoPing(name) && !isPerlLocalEchoPing(name) {
			return perlSenderProbe{}, fmt.Errorf("unsupported Perl assigned probe")
		}
		probe, ok := probes[name].(map[string]any)
		if !ok {
			return perlSenderProbe{}, fmt.Errorf("missing Perl assigned probe")
		}
		var config strings.Builder
		config.WriteString(prefix)
		fmt.Fprintf(&config, "*** Probes ***\n+ %s\n", name)
		if name != "AnotherDNS" && name != "AnotherSSH" && name != "WebProxyFilter" && name != "SendEmail" {
			config.WriteString("binary = /bin/true\n")
		}
		if name == "RemoteFPing" {
			config.WriteString("rhost = localhost\nrbinary = /bin/true\n")
		}
		var forkControl *PerlForkControl
		var sshInitHost string
		targetDefaults := make(map[string]string)
		for key, value := range probe {
			networkFork := name == "AnotherDNS" || name == "AnotherSSH"
			curlFork := name == "Curl" || name == "AnotherCurl"
			echoFork := isPerlEchoPing(name)
			localEchoFork := isPerlLocalEchoPing(name)
			if (echoFork || localEchoFork) && key == "timeout" {
				scalar, err := perlScalar(value)
				if err != nil {
					return perlSenderProbe{}, fmt.Errorf("invalid Perl EchoPing timeout")
				}
				timeout, err := perlEchoTimeout(scalar)
				if err != nil {
					return perlSenderProbe{}, err
				}
				if forkControl == nil {
					forkControl = &PerlForkControl{Forks: 5}
				}
				if localEchoFork {
					forkControl.TimeoutSeconds = 0
				} else if timeout%time.Second == 0 {
					forkControl.TimeoutSeconds = int(timeout / time.Second)
				} else {
					forkControl.TimeoutSeconds = 0
					forkControl.Timeout = timeout
				}
				targetDefaults[key] = scalar
				continue
			}
			if (name == "DNS" || name == "SSH" || name == "TCPPing" || name == "TraceroutePing" || name == "Qstat" || name == "SipSak" || name == "IRTT" || name == "WebProxyFilter" || name == "SendEmail" || networkFork || curlFork || echoFork || localEchoFork) && (key == "forks" || key == "timeout") {
				scalar, err := perlScalar(value)
				if err != nil || scalar == "" || strings.Trim(scalar, "0123456789") != "" {
					return perlSenderProbe{}, fmt.Errorf("invalid Perl fork setting")
				}
				number, err := strconv.Atoi(scalar)
				if err != nil {
					return perlSenderProbe{}, fmt.Errorf("invalid Perl fork setting")
				}
				if forkControl == nil {
					forkControl = &PerlForkControl{Forks: 5}
					if !networkFork && !curlFork && !localEchoFork {
						forkControl.TimeoutSeconds = 5
					}
				}
				if key == "forks" {
					if number < 1 || number > 64 {
						return perlSenderProbe{}, fmt.Errorf("Perl fork count out of bounds")
					}
					forkControl.Forks = number
				} else {
					if number > 86400 {
						return perlSenderProbe{}, fmt.Errorf("Perl fork timeout out of bounds")
					}
					if !curlFork {
						forkControl.TimeoutSeconds = number
					}
					if networkFork || name == "WebProxyFilter" {
						targetDefaults[key] = scalar
					}
					if name == "Qstat" {
						fmt.Fprintf(&config, "timeout = %s\n", scalar)
					}
				}
				continue
			}
			if curlFork && isPerlCurlLocalSetting(key) {
				if !validPerlTargetSetting(name, key) {
					return perlSenderProbe{}, fmt.Errorf("unsupported Perl Curl setting")
				}
				if err := validatePerlCurlLocalSetting(key, value); err != nil {
					return perlSenderProbe{}, err
				}
				continue
			}
			if name == "IRTT" && (key == "tmpdir" || key == "readfrompollinterval") {
				scalar, err := perlScalar(value)
				if err != nil || (key == "tmpdir" && scalar != "/tmp/smokeping-irtt") ||
					(key == "readfrompollinterval" && scalar != "5") {
					return perlSenderProbe{}, fmt.Errorf("unsupported Perl IRTT sharing setting")
				}
				continue
			}
			if name == "EchoPingHttps" && key == "prot" {
				scalar, err := perlScalar(value)
				if err != nil || scalar != "443" {
					return perlSenderProbe{}, fmt.Errorf("unsupported Perl EchoPingHttps prot setting")
				}
				continue
			}
			if name == "WebProxyFilter" && key == "more_hosts" {
				scalar, err := perlScalar(value)
				if err != nil || scalar == "" {
					return perlSenderProbe{}, fmt.Errorf("invalid Perl target default")
				}
				targetDefaults[key] = scalar
				continue
			}
			if (networkFork || name == "SSH" || name == "SipSak" || name == "IRTT" || name == "SendEmail" || echoFork || localEchoFork) && key != "pings" && validPerlTargetSetting(name, key) {
				scalar, err := perlScalar(value)
				if err != nil || scalar == "" {
					return perlSenderProbe{}, fmt.Errorf("invalid Perl target default")
				}
				targetDefaults[key] = scalar
				continue
			}
			switch key {
			case "from", "to", "subject", "bodysize":
				if name != "SendEmail" {
					return perlSenderProbe{}, fmt.Errorf("unsupported Perl probe setting")
				}
			case "deny_re", "min_interval", "useragent", "maxsize":
				if name != "WebProxyFilter" {
					return perlSenderProbe{}, fmt.Errorf("unsupported Perl probe setting")
				}
			case "game", "port", "sourceport":
				if name != "Qstat" {
					return perlSenderProbe{}, fmt.Errorf("unsupported Perl probe setting")
				}
			case "init_host":
				if name != "SSH" {
					return perlSenderProbe{}, fmt.Errorf("unsupported Perl probe setting")
				}
				scalar, err := perlScalar(value)
				if err != nil || !validSSHInitHost(scalar) {
					return perlSenderProbe{}, fmt.Errorf("invalid Perl SSH initialization host")
				}
				sshInitHost = scalar
				continue
			case "binary":
				if name == "AnotherDNS" || name == "AnotherSSH" || name == "WebProxyFilter" || name == "SendEmail" {
					return perlSenderProbe{}, fmt.Errorf("unsupported Perl probe setting")
				}
				if _, err := perlScalar(value); err != nil {
					return perlSenderProbe{}, fmt.Errorf("invalid Perl probe binary")
				}
				continue
			case "rhost", "rbinary", "ruser", "rport":
				if name != "RemoteFPing" {
					return perlSenderProbe{}, fmt.Errorf("unsupported Perl probe setting")
				}
				if _, err := perlScalar(value); err != nil {
					return perlSenderProbe{}, fmt.Errorf("invalid Perl remote-shell setting")
				}
				continue
			case "binaryv6":
				if name != "TraceroutePing" {
					return perlSenderProbe{}, fmt.Errorf("unsupported Perl probe setting")
				}
				if _, err := perlScalar(value); err != nil {
					return perlSenderProbe{}, fmt.Errorf("invalid Perl probe binary")
				}
				continue
			case "step", "pings", "offset", "packetsize", "fwmark", "blazemode", "protocol", "usestdout", "timeout", "hostinterval", "mininterval", "sourceaddress", "tos", "interface", "tcp":
			default:
				return perlSenderProbe{}, fmt.Errorf("unsupported Perl probe setting")
			}
			scalar, err := perlScalar(value)
			if err != nil {
				return perlSenderProbe{}, fmt.Errorf("invalid Perl probe setting")
			}
			fmt.Fprintf(&config, "%s = %s\n", key, scalar)
		}
		fmt.Fprintf(&config, "*** Targets ***\nprobe = %s\n+ target\nhost = 127.0.0.1\n", name)
		if name == "TraceroutePing" {
			config.WriteString("desthost = 127.0.0.1\n")
		}
		if name == "Curl" || name == "AnotherCurl" {
			config.WriteString("urlformat = http://%host%/\n")
		}
		if name == "EchoPingHttp" || name == "EchoPingHttps" || name == "EchoPingIcp" {
			config.WriteString("url = /\n")
		}
		switch name {
		case "EchoPingPlugin":
			config.WriteString("plugin = placeholder\n")
		case "EchoPingDNS":
			config.WriteString("dns_request = placeholder.test\n")
		case "EchoPingWhois":
			config.WriteString("whois_request = placeholder.test\n")
		}
		parsed, err := Parse(strings.NewReader(config.String()))
		if err != nil {
			return perlSenderProbe{}, fmt.Errorf("invalid Perl probe or scheduling settings")
		}
		settings := perlSenderProbe{probe: parsed.Probes[name], step: parsed.Step, pings: parsed.Pings, offset: parsed.Offset, fork: forkControl, targetDefaults: targetDefaults, sshInitHost: sshInitHost}
		if !parsed.SerialProbes {
			if settings.probe.Step != 0 {
				settings.step = settings.probe.Step
			}
			if settings.probe.Offset != "" {
				settings.offset = settings.probe.Offset
			}
		} else if settings.offset == "" {
			settings.offset = "random"
		}
		if settings.probe.Pings != 0 {
			settings.pings = settings.probe.Pings
		}
		cache[name] = settings
		return settings, nil
	}
	cfg := PerlSenderConfiguration{Generation: last, Serial: mode == "no"}
	if err := collectPerlTargets(targets, "", "", nil, resolve, &cfg.Assignments, &cfg.ForkTargetTimeouts); err != nil {
		return PerlSenderConfiguration{}, err
	}
	if len(cfg.Assignments) == 0 {
		return PerlSenderConfiguration{}, fmt.Errorf("Perl configuration has no assigned targets")
	}
	for name, probe := range cache {
		if name == "SSH" {
			cfg.SSHInitHost = probe.sshInitHost
		}
		if probe.fork != nil {
			if cfg.ForkControls == nil {
				cfg.ForkControls = make(map[string]PerlForkControl)
			}
			cfg.ForkControls[name] = *probe.fork
		}
	}
	return cfg, nil
}

type perlSenderProbe struct {
	probe          *ProbeConfig
	step, pings    int
	offset         string
	fork           *PerlForkControl
	targetDefaults map[string]string
	sshInitHost    string
}

func perlScalar(value any) (string, error) {
	var s string
	switch v := value.(type) {
	case string:
		s = v
	case json.Number:
		s = string(v)
	default:
		return "", fmt.Errorf("expected scalar")
	}
	if len(s) > 1024 || strings.TrimSpace(s) != s || strings.Contains(s, "#") ||
		strings.HasSuffix(s, `\`) || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("invalid scalar")
	}
	return s, nil
}

var perlTargetSettings = []string{"pings", "lookup", "server", "timeout", "require_noerror", "require_answers",
	"port", "ipversion", "protocol", "mininterval", "recordtype", "authoritative", "require_nxdomain", "greeting", "interval",
	"desthost", "minttl", "maxttl", "wait", "keytype", "ssh_af", "urlformat", "agent", "interface", "insecure_ssl",
	"follow_redirects", "include_redirects", "expect", "require_zero_status", "extrare", "write_out",
	"user", "keep_second", "sipsak_timeout", "dscp", "length", "localaddr", "metric", "fill", "serverfill",
	"waittime", "size", "udp", "priority", "tos", "deny_re", "more_hosts", "url",
	"ignore_cache", "revalidate_data", "accept_redirects", "plugin", "dns_request", "dns_type", "dns_tcp",
	"ldap_request", "ldap_base", "ldap_scope", "whois_request"}

func isPerlCurlLocalSetting(key string) bool {
	switch key {
	case "urlformat", "agent", "interface", "timeout", "insecure_ssl", "follow_redirects", "include_redirects",
		"expect", "require_zero_status", "extrare", "write_out":
		return true
	}
	return false
}

func validatePerlCurlLocalSetting(key string, value any) error {
	scalar, err := perlScalar(value)
	if err != nil {
		return fmt.Errorf("invalid Perl Curl local-only setting")
	}
	switch key {
	case "timeout":
		n, err := strconv.Atoi(scalar)
		if err != nil || scalar == "" || strings.Trim(scalar, "0123456789") != "" || n > 86400 {
			return fmt.Errorf("invalid Perl Curl local-only setting")
		}
	case "insecure_ssl":
		if scalar != "0" && scalar != "1" {
			return fmt.Errorf("invalid Perl Curl local-only setting")
		}
	case "follow_redirects", "include_redirects", "require_zero_status":
		if scalar != "yes" && scalar != "no" {
			return fmt.Errorf("invalid Perl Curl local-only setting")
		}
	case "extrare":
		if scalar != "/ /" {
			return fmt.Errorf("unsupported Perl Curl regular expression")
		}
	case "urlformat":
		if scalar == "" {
			return fmt.Errorf("invalid Perl Curl local-only setting")
		}
		for _, url := range strings.Fields(scalar) {
			if strings.HasPrefix(url, "-") {
				return fmt.Errorf("invalid Perl Curl local-only setting")
			}
		}
	case "interface":
		if strings.ContainsAny(scalar, " \t") {
			return fmt.Errorf("invalid Perl Curl local-only setting")
		}
	case "agent":
		if strings.HasPrefix(scalar, `"`) || strings.HasPrefix(scalar, `'`) ||
			strings.HasSuffix(scalar, `"`) || strings.HasSuffix(scalar, `'`) {
			return fmt.Errorf("invalid Perl Curl local-only setting")
		}
	case "write_out":
		switch scalar {
		case "time_total", "time_namelookup", "time_redirect", "time_connect", "time_appconnect", "time_pretransfer", "time_starttransfer":
		default:
			return fmt.Errorf("unsupported Perl Curl timing selector")
		}
	}
	return nil
}

func validPerlTargetSetting(probe, key string) bool {
	switch probe {
	case "DNS":
		switch key {
		case "pings", "lookup", "server", "timeout", "require_noerror", "require_answers":
			return true
		}
	case "AnotherDNS":
		switch key {
		case "pings", "lookup", "timeout", "require_noerror", "require_answers", "port", "ipversion", "protocol", "mininterval", "recordtype", "authoritative", "require_nxdomain":
			return true
		}
	case "AnotherSSH":
		switch key {
		case "pings", "port", "timeout", "mininterval", "greeting", "interval":
			return true
		}
	case "TCPPing":
		return key == "pings" || key == "port"
	case "SSH":
		switch key {
		case "pings", "port", "keytype", "ssh_af":
			return true
		}
	case "TraceroutePing":
		switch key {
		case "pings", "desthost", "minttl", "maxttl", "wait":
			return true
		}
	case "Curl":
		return key == "pings" || (key != "write_out" && isPerlCurlLocalSetting(key))
	case "AnotherCurl":
		return key == "pings" || (key != "expect" && key != "require_zero_status" && isPerlCurlLocalSetting(key))
	case "Qstat":
		return key == "pings"
	case "SipSak":
		switch key {
		case "pings", "user", "port", "keep_second", "sipsak_timeout":
			return true
		}
	case "IRTT":
		switch key {
		case "pings", "interval", "ipversion", "dscp", "length", "localaddr", "metric", "fill", "serverfill":
			return true
		}
	case "EchoPing", "EchoPingChargen", "EchoPingDiscard", "EchoPingSmtp":
		switch key {
		case "pings", "timeout", "waittime", "size", "udp", "fill", "priority", "tos", "ipversion":
			return true
		}
	case "EchoPingHttp", "EchoPingHttps":
		switch key {
		case "pings", "timeout", "waittime", "priority", "tos", "ipversion", "url", "port", "ignore_cache", "revalidate_data", "accept_redirects":
			return true
		}
	case "EchoPingIcp":
		switch key {
		case "pings", "timeout", "waittime", "priority", "tos", "ipversion", "url":
			return true
		}
	case "EchoPingPlugin", "EchoPingDNS", "EchoPingLDAP", "EchoPingWhois":
		switch key {
		case "pings", "timeout", "waittime", "priority", "tos", "ipversion", "plugin":
			return true
		case "dns_request", "dns_type", "dns_tcp":
			return probe == "EchoPingDNS"
		case "ldap_request", "ldap_base", "ldap_scope":
			return probe == "EchoPingLDAP"
		case "whois_request":
			return probe == "EchoPingWhois"
		}
	case "WebProxyFilter":
		switch key {
		case "pings", "timeout", "deny_re", "more_hosts":
			return true
		}
	case "SendEmail":
		return key == "pings" || key == "port"
	}
	return false
}

func collectPerlTargets(node map[string]any, path, inheritedProbe string, inheritedSettings map[string]string, resolve func(string) (perlSenderProbe, error), out *[]SenderAssignment, forkTimeouts *map[string]time.Duration) error {
	if _, exists := node["transport"]; exists {
		return fmt.Errorf("encrypted DNS transport cannot be assigned by Perl")
	}
	if _, exists := node["endpoint"]; exists {
		return fmt.Errorf("encrypted DNS endpoint cannot be assigned by Perl")
	}
	if _, exists := node["tls_server_name"]; exists {
		return fmt.Errorf("encrypted DNS TLS server name cannot be assigned by Perl")
	}
	selected := inheritedProbe
	if value, exists := node["probe"]; exists {
		var err error
		selected, err = perlScalar(value)
		if err != nil {
			return fmt.Errorf("invalid Perl target probe")
		}
	}
	targetSettings := make(map[string]string, len(inheritedSettings))
	for key, value := range inheritedSettings {
		targetSettings[key] = value
	}
	for _, key := range perlTargetSettings {
		if value, exists := node[key]; exists {
			scalar, err := perlScalar(value)
			if err != nil || (scalar == "" && key != "expect") {
				return fmt.Errorf("invalid Perl target setting")
			}
			targetSettings[key] = scalar
		}
	}
	if value, exists := node["host"]; exists {
		host, err := perlScalar(value)
		if err != nil || path == "" || host == "" {
			return fmt.Errorf("invalid or unsupported Perl assigned target")
		}
		if len(*out) >= 1000 {
			return fmt.Errorf("too many Perl assigned targets")
		}
		settings, err := resolve(selected)
		if err != nil {
			return err
		}
		effectiveSettings := make(map[string]string, len(targetSettings)+len(settings.targetDefaults))
		for key, value := range targetSettings {
			effectiveSettings[key] = value
		}
		for key, value := range settings.targetDefaults {
			if _, exists := effectiveSettings[key]; !exists {
				effectiveSettings[key] = value
			}
		}
		probe, step, pings, offset := settings.probe, settings.step, settings.pings, settings.offset
		for key := range effectiveSettings {
			if !validPerlTargetSetting(selected, key) {
				return fmt.Errorf("unsupported Perl target setting")
			}
			if (selected == "Curl" || selected == "AnotherCurl") && key != "pings" {
				if err := validatePerlCurlLocalSetting(key, effectiveSettings[key]); err != nil {
					return err
				}
			}
		}
		// Native parsing enforces host syntax and rejects dynamic/multihost entries.
		var remoteSettings string
		if selected == "RemoteFPing" {
			remoteSettings = "rhost = localhost\nrbinary = /bin/true\n"
		}
		binarySetting := "binary = /bin/true\n"
		if selected == "AnotherDNS" || selected == "AnotherSSH" || selected == "WebProxyFilter" || selected == "SendEmail" {
			binarySetting = ""
		}
		if selected == "WebProxyFilter" {
			options := probe.WebProxyFilter
			binarySetting = fmt.Sprintf("deny_re = %s\nmin_interval = %s\nuseragent = %s\nmaxsize = %d\n",
				options.DenyREText, strconv.FormatFloat(options.MinInterval.Seconds(), 'f', -1, 64), options.UserAgent, options.MaxSize)
		}
		if selected == "SendEmail" {
			options := probe.SendEmail
			binarySetting = fmt.Sprintf("from = %s\nto = %s\nsubject = %s\nbodysize = %d\n",
				options.From, options.To, options.Subject, options.BodySize)
		}
		targetText := fmt.Sprintf("*** General ***\ndatadir = /tmp\n*** Database ***\nstep = %d\npings = %d\nAVERAGE 0.5 1 100\n*** Probes ***\n+ %s\n%s%s*** Targets ***\nprobe = %s\n+ target\nhost = %s\n", step, pings, selected, binarySetting, remoteSettings, selected, host)
		if selected == "Curl" || selected == "AnotherCurl" {
			targetText += "urlformat = http://%host%/\n"
		}
		if selected == "EchoPingHttp" || selected == "EchoPingHttps" || selected == "EchoPingIcp" {
			if _, exists := effectiveSettings["url"]; !exists {
				targetText += "url = /\n"
			}
		}
		var mandatory string
		switch selected {
		case "EchoPingPlugin":
			mandatory = "plugin"
		case "EchoPingDNS":
			mandatory = "dns_request"
		case "EchoPingWhois":
			mandatory = "whois_request"
		}
		if mandatory != "" {
			if _, exists := effectiveSettings[mandatory]; !exists {
				targetText += mandatory + " = placeholder\n"
			}
		}
		for _, key := range perlTargetSettings {
			if (selected == "Curl" || selected == "AnotherCurl") && key != "pings" {
				continue
			}
			if value, exists := effectiveSettings[key]; exists {
				targetText += fmt.Sprintf("%s = %s\n", key, value)
			}
		}
		targetConfig, err := Parse(strings.NewReader(targetText))
		if err != nil || len(targetConfig.Targets) != 1 || targetConfig.Targets[0].Dynamic || targetConfig.Targets[0].Host != host {
			return fmt.Errorf("invalid Perl assigned target settings")
		}
		target := targetConfig.Targets[0]
		if target.Pings != 0 {
			pings = target.Pings
		}
		assignment := SenderAssignment{Path: path, Pings: pings, Config: &SenderProbeConfig{
			Host: host, Probe: selected, Step: step, Offset: offset,
		}}
		if selected == "DNS" {
			assignment.Config.DNSLookup = target.Lookup
			assignment.Config.DNSServer = target.Server
			assignment.Config.DNSTimeout = target.DNSTimeout
			assignment.Config.DNSRequireNoError = target.DNSRequireNoError
			assignment.Config.DNSRequireAnswers = target.DNSRequireAnswers
		} else if selected == "AnotherDNS" {
			options := target.AnotherDNS
			assignment.Config.AnotherDNS = &options
		} else if selected == "AnotherSSH" {
			options := target.AnotherSSH
			assignment.Config.AnotherSSH = &options
		} else if selected == "SSH" {
			options := target.SSH
			assignment.Config.SSH = &options
		} else if selected == "TCPPing" {
			assignment.Config.TCPPort = target.Port
		} else if selected == "TraceroutePing" {
			assignment.Config.TraceroutePing = &SenderTraceroutePingConfig{
				DestHost: target.TraceDestHost, MinTTL: target.TraceMinTTL, MaxTTL: target.TraceMaxTTL, Wait: target.TraceWait,
			}
		} else if selected == "Qstat" {
			options := probe.Qstat
			assignment.Config.Qstat = &options
		} else if selected == "SipSak" {
			options := target.SipSak
			assignment.Config.SipSak = &options
		} else if selected == "IRTT" {
			options := target.IRTT
			assignment.Config.IRTT = &options
		} else if isPerlEchoPing(selected) {
			options := target.EchoPing
			assignment.Config.EchoPing = &SenderEchoPingConfig{
				Timeout: options.Timeout, WaitTime: options.WaitTime, Size: options.Size, Fill: options.Fill,
				Priority: options.Priority, TOS: options.TOS, IPVersion: options.IPVersion, UDP: options.UDP,
			}
		} else if selected == "WebProxyFilter" {
			options := target.WebProxyFilter
			assignment.Config.WebProxyFilter = &SenderWebProxyFilterConfig{
				DenyREText: options.DenyREText, MoreHosts: options.MoreHosts, Timeout: options.Timeout,
				MinInterval: options.MinInterval, UserAgent: options.UserAgent, MaxSize: options.MaxSize,
			}
		} else if selected == "SendEmail" {
			assignment.Config.SendEmail = &SenderSendEmailConfig{Options: probe.SendEmail, Port: target.Port}
		} else if isPerlLocalEchoPing(selected) {
			// Request and transfer settings are retained from the matching local target.
		} else if selected != "Curl" && selected != "AnotherCurl" {
			assignment.Config.Protocol = probe.Protocol
			assignment.Config.MinIntervalMillis = probe.MinIntervalMillis
			assignment.Config.HostIntervalMillis = probe.HostIntervalMillis
			assignment.Config.TimeoutMillis = probe.TimeoutMillis
			assignment.Config.PacketSize = probe.PacketSize
			assignment.Config.BlazeMode = probe.BlazeMode
			assignment.Config.UseStdout = probe.UseStdout
			assignment.Config.NFSTCP = probe.NFSTCP
			assignment.Config.SourceAddress = probe.SourceAddress
			assignment.Config.Interface = probe.Interface
			assignment.Config.TOS = probe.TOS
			assignment.Config.FWMark = probe.FWMark
		}
		if _, explicit := effectiveSettings["timeout"]; explicit && settings.fork != nil {
			var timeout time.Duration
			switch selected {
			case "DNS":
				timeout = target.DNSTimeout
			case "AnotherDNS":
				timeout = target.AnotherDNS.Timeout
			case "AnotherSSH":
				timeout = target.AnotherSSH.Timeout
			case "EchoPing", "EchoPingChargen", "EchoPingDiscard", "EchoPingSmtp":
				timeout, err = perlEchoTimeout(target.EchoPing.Timeout)
				if err != nil {
					return err
				}
			case "WebProxyFilter":
				timeout = target.WebProxyFilter.Timeout
			}
			if timeout > 0 {
				if *forkTimeouts == nil {
					*forkTimeouts = make(map[string]time.Duration)
				}
				(*forkTimeouts)[path] = timeout
			}
		}
		*out = append(*out, assignment)
	}
	keys := make([]string, 0, len(node))
	for key := range node {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := node[key]
		switch key {
		case "probe", "host", "pings", "lookup", "server", "timeout", "require_noerror", "require_answers",
			"port", "ipversion", "protocol", "mininterval", "recordtype", "authoritative", "require_nxdomain", "greeting", "interval",
			"desthost", "minttl", "maxttl", "wait", "keytype", "ssh_af", "urlformat", "agent", "interface", "insecure_ssl",
			"follow_redirects", "include_redirects", "expect", "require_zero_status", "extrare", "write_out",
			"user", "keep_second", "sipsak_timeout", "dscp", "length", "localaddr", "metric", "fill", "serverfill",
			"waittime", "size", "udp", "priority", "tos", "deny_re", "more_hosts", "url",
			"ignore_cache", "revalidate_data", "accept_redirects", "plugin", "dns_request", "dns_type", "dns_tcp",
			"ldap_request", "ldap_base", "ldap_scope", "whois_request":
			continue
		case "menu", "title", "remark", "hide", "slaves", "nomasterpoll", "_order":
			switch value.(type) {
			case string, json.Number:
				continue
			default:
				return fmt.Errorf("invalid Perl target metadata")
			}
		case "alerts", "_varlist":
			if _, ok := value.(string); ok && key == "alerts" {
				continue
			}
			items, ok := value.([]any)
			if !ok {
				return fmt.Errorf("invalid Perl target metadata")
			}
			for _, item := range items {
				if _, ok := item.(string); !ok {
					return fmt.Errorf("invalid Perl target metadata")
				}
			}
			continue
		}
		if !safeName.MatchString(key) || len(path)+len(key)+1 > 4096 {
			return fmt.Errorf("invalid Perl target path")
		}
		if value == nil {
			continue
		}
		child, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("unsupported Perl target setting")
		}
		childPath := key
		if path != "" {
			childPath = path + "/" + key
		}
		if err := collectPerlTargets(child, childPath, selected, targetSettings, resolve, out, forkTimeouts); err != nil {
			return err
		}
	}
	return nil
}
